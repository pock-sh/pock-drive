"""rosetta material export on usd-toolbox material packages.

rosetta's materialExport reads only usd-toolbox packages: a root layer with
defaultPrim "Materials" whose customLayerData carries olsyn_manifestJson
(schema_version 1, materials[] with OpenPBR surface inputs as texture tiers
or constants, tiling), textures stored as textures/<sha256>.<ext>, and a
MaterialX OpenPBR network on each Material. package() builds small ones of
exactly that form.

Every test runs against the stub host (tests/rosetta_stub.py, which emulates
the component from the same manifest) and, when DRIVE_TEST_ROSETTA_MATERIAL_WASM
(or else DRIVE_TEST_ROSETTA_WASM, as CI sets it) names a component (.wasm, or
a .cwasm built for this machine), against that component through the
worker's own host child. The "real" variants skip when neither is set:

    DRIVE_TEST_ROSETTA_MATERIAL_WASM=/path/rosetta_component.wasm \\
        uv run pytest -q tests/test_material_component.py
"""

import dataclasses
import hashlib
import io
import json
import os
import subprocess
import sys
import zipfile
from pathlib import Path

import pytest
from PIL import Image

from drive_worker.preview import _child_env
from drive_worker.transforms import PermanentFailure, rosetta

STUB = Path(__file__).with_name("rosetta_stub.py")
# CI sets DRIVE_TEST_ROSETTA_WASM to the image's pinned component (519ec66 has
# materialExport), so the real variants run there too; the maps ones skip on a
# component without materialExport.maps (before 278eab3).
REAL = (os.environ.get("DRIVE_TEST_ROSETTA_MATERIAL_WASM", "").strip()
        or os.environ.get("DRIVE_TEST_ROSETTA_WASM", "").strip())
TIMEOUT = 240
# A host memory cap above the component's initial memory (132 pages, 8.25 MiB)
# that a 2048 px export of 2048 px maps runs out of.
MEMORY_CAP_TEST_MB = 16
_compiled = {}

# manifest slot -> (section, role, OpenPBR input, USD type, MaterialX node)
SLOTS = {
    "base_color": ("surface", "base_color", "base_color", "color3f", "ND_image_color3"),
    "roughness": ("surface", "roughness", "specular_roughness", "float", "ND_image_float"),
    "normal": ("geometry", "normal", "geometry_normal", "color3f", "ND_image_color3"),
    "height": ("geometry", "height", None, "float", "ND_image_float"),
    "opacity": ("geometry", "opacity", "geometry_opacity", "float", "ND_image_float"),
}
TIERS = {"preview": 64, "1k": 128, "2k": 256}
REVIT = {(): ["base_color.jpg", "revit-material.json"],
         ("roughness", "normal"): ["base_color.jpg", "bump.png", "glossiness.png", "revit-material.json"],
         ("height",): ["base_color.jpg", "bump.png", "revit-material.json"],
         ("opacity",): ["base_color.jpg", "cutout.png", "revit-material.json"]}
PREVIEW = ["preview-material.json", "preview.jpg", "swatch.jpg"]
# maps (rosetta 278eab3): each textured slot's highest tier as <slot>.<ext>, and maps.json.
MAPS = {(): ["base_color.jpg", "maps.json"],
        ("roughness", "normal"): ["base_color.jpg", "maps.json", "normal.png", "roughness.png"],
        ("height",): ["base_color.jpg", "height.png", "maps.json"],
        ("opacity",): ["base_color.jpg", "maps.json", "opacity.png"]}


def _image(slot, size):
    if slot == "base_color":
        im = Image.new("RGB", (size, size), (150, 100, 60))
        im.paste((90, 60, 30), (0, 0, size // 2, size // 2))
        fmt, ext, mime = "JPEG", "jpg", "image/jpeg"
    elif slot == "normal":
        im, fmt, ext, mime = Image.new("RGB", (size, size), (128, 128, 255)), "PNG", "png", "image/png"
    else:
        value = {"roughness": 140, "height": 100, "opacity": 255}[slot]
        im = Image.new("L", (size, size), value)
        im.paste(value // 2, (0, 0, size // 2, size))
        fmt, ext, mime = "PNG", "png", "image/png"
    buf = io.BytesIO()
    im.save(buf, fmt)
    return buf.getvalue(), ext, mime


def _texture(slot, files):
    """A manifest texture input, its tiers written into files {path: bytes}."""
    tiers = {}
    for tier, size in TIERS.items():
        data, ext, mime = _image(slot, size)
        sha = hashlib.sha256(data).hexdigest()
        files[f"textures/{sha}.{ext}"] = data
        tiers[tier] = {"hash": sha, "extension": ext, "media_type": mime, "width": size, "height": size}
    linear = slot != "base_color"
    return {"kind": "texture", "texture": {
        "role": SLOTS[slot][1], "tiers": tiers, "color_space": "linear" if linear else "srgb",
        "channel": "rgb" if slot in ("base_color", "normal") else "r",
        "normal_convention": "open_gl" if slot == "normal" else None}}


def _usd_string(text):
    return '"' + text.replace("\\", "\\\\").replace('"', '\\"') + '"'


def material(ident, name, slots=(), files=None):
    """One manifest material and its Material prim (USDA), textures into files."""
    textured = {slot: _texture(slot, files) for slot in ("base_color", *slots)}
    constant = {"kind": "constant", "value": 0.5}
    surface = {"base_color": textured["base_color"], "base_metalness": {"kind": "constant", "value": 0.0},
               "specular_roughness": textured.get("roughness", constant)}
    for key in ("specular_ior", "specular_weight", "specular_anisotropy", "transmission_weight",
                "transmission_thickness", "coat_weight", "coat_roughness", "fuzz_weight", "fuzz_roughness",
                "subsurface_weight", "emission_color"):
        surface[key] = None
    geometry = {"normal": textured.get("normal"), "height": textured.get("height"), "bump": None,
                "opacity": textured.get("opacity"), "ambient_occlusion": None}
    tiling = {"width_mm": 1000.0, "height_mm": 1000.0, "repeat": "straight", "install_pattern": None}
    entry = {"id": ident, "name": name, "model": "open_pbr", "surface": surface, "geometry": geometry,
             "tiling": tiling, "auxiliary": [],
             "provenance": {"builder": "usd-toolbox", "builder_version": "0.1.3", "built_at": "2026-11-19T00:00:00Z",
                            "source_identifier": None, "supplier_source": None, "version": None, "metadata": {},
                            "derivations": {}, "source_assets": {}, "events": []}, "variants": []}
    prim = ident.replace("-", "_")
    path = f"/Materials/{prim}"
    inputs, shaders = [], []
    if "roughness" not in slots:
        inputs.append("float inputs:specular_roughness = 0.5")
    for slot, value in textured.items():
        _, role, pbr, usd_type, node = SLOTS[slot]
        tier = value["texture"]["tiers"]["2k"]
        if pbr:
            inputs.append(f"{usd_type} inputs:{pbr}.connect = <{path}/{pbr}_texture.outputs:out>")
        shaders.append(f'''
        def Shader "{pbr or slot}_texture"
        {{
            token info:id = "{node}"
            asset inputs:file = @./textures/{tier["hash"]}.{tier["extension"]}@ (
                assetInfo = {{
    token pock_role = "{role}"
    string pock_sha256 = "{tier["hash"]}"
    token pock_tier = "2k"
}}
            )
            token inputs:colorspace = "{value["texture"]["color_space"]}"
            token inputs:channel = "{value["texture"]["channel"]}"
            {usd_type} outputs:out
        }}''')
    joined = "\n            ".join(inputs)
    usda = f'''    def Material "{prim}" (
        assetInfo = {{
    string identifier = "{ident}"
    string name = "{name}"
}}
        customData = {{
    string olsyn_tiling = {_usd_string(json.dumps(tiling, separators=(",", ":")))}
}}
    )
    {{
        token outputs:surface
        token outputs:surface.connect = <{path}/OpenPBR.outputs:out>
        def Shader "OpenPBR"
        {{
            token info:id = "ND_open_pbr_surface_surfaceshader"
            token outputs:out
            float inputs:base_metalness = 0.0
            {joined}
        }}{"".join(shaders)}
    }}
'''
    return entry, usda


def package_files(materials):
    """materials: [(id, name, slots)] -> ({path: bytes} with material.usda at
    the root, the manifest's materials)."""
    files, entries, prims = {}, [], []
    for ident, name, slots in materials:
        entry, usda = material(ident, name, slots, files)
        entries.append(entry)
        prims.append(usda)
    manifest = json.dumps({"schema_version": 1, "materials": entries}, separators=(",", ":"))
    root = f'''#usda 1.0
(
    defaultPrim = "Materials"
    metersPerUnit = 1.0
    upAxis = "Y"
    customLayerData = {{
    string pock_buildTime = "2026-11-19 0:00:00.0 +00:00:00"
    string olsyn_builder = "usd-toolbox"
    string olsyn_builderVersion = "0.1.3"
    string olsyn_manifestJson = {_usd_string(manifest)}
    string pock_manifestSha256 = "{hashlib.sha256(manifest.encode()).hexdigest()}"
}}
)

def Scope "Materials"
{{
{"".join(prims)}}}
'''
    return {"material.usda": root.encode(), **files}, entries


def usdz(files):
    """A usdz: stored, material.usda first, every file's data 64-byte aligned."""
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w", zipfile.ZIP_STORED) as z:
        for name in ["material.usda", *sorted(n for n in files if n != "material.usda")]:
            info = zipfile.ZipInfo(name, date_time=(1980, 1, 1, 0, 0, 0))
            start = buf.tell() + 30 + len(name.encode())
            pad = (-(start + 4)) % 64
            info.extra = b"\x86\x19" + pad.to_bytes(2, "little") + b"\x00" * pad  # usdz padding field 0x1986
            z.writestr(info, files[name])
    return buf.getvalue()


def package(tmp_path, materials=(("OAK-NATURAL", "Oak", ()),), missing=(), packed=True):
    """Stage a package as the worker would: one usdz (the form a library holds),
    or (packed=False) material.usda with its textures/ beside it.
    missing: roles whose texture files are left out."""
    files, entries = package_files(materials)
    if missing:
        for entry in entries:
            for section in ("surface", "geometry"):
                for key, value in entry[section].items():
                    if value and value.get("kind") == "texture" and value["texture"]["role"] in missing:
                        for tier in value["texture"]["tiers"].values():
                            files.pop(f"textures/{tier['hash']}.{tier['extension']}", None)
    root = tmp_path / "inputs"
    source = root / "source"
    source.mkdir(parents=True)
    if packed:
        src = source / "material.usdz"
        src.write_bytes(usdz(files))
    else:
        for name, data in files.items():
            (source / name).parent.mkdir(parents=True, exist_ok=True)
            (source / name).write_bytes(data)
        src = source / "material.usda"
    out = tmp_path / "output"
    out.mkdir()
    return src, root, out


def _precompile(wasm, tmp_path_factory):
    if not wasm.endswith(".wasm"):
        return wasm
    if wasm not in _compiled:
        out = str(tmp_path_factory.mktemp("rosetta") / "material.cwasm")
        code = "import sys; from drive_worker.preview.rosetta_host import precompile; precompile(sys.argv[1], sys.argv[2])"
        subprocess.run([sys.executable, "-c", code, wasm, out], env=_child_env(), timeout=600, check=True,
                       stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL)
        _compiled[wasm] = out
    return _compiled[wasm]


@pytest.fixture(params=["stub", pytest.param("real", marks=pytest.mark.skipif(
    not REAL, reason="set DRIVE_TEST_ROSETTA_MATERIAL_WASM (or DRIVE_TEST_ROSETTA_WASM) to a rosetta component with materialExport"))])
def component(request, tmp_path, monkeypatch, tmp_path_factory):
    """(component, real): the component path the host child loads."""
    if request.param == "real":
        if not os.path.isfile(REAL):
            pytest.fail(f"rosetta component {REAL} is not a file")
        yield _precompile(REAL, tmp_path_factory), True
    else:
        path = tmp_path / "stub.wasm"
        path.write_text(json.dumps({"ops": ["convert", "materialExport.revit", "materialExport.preview",
                                            "materialExport.maps"]}))
        monkeypatch.setattr(rosetta, "_command",
                            lambda comp, memory_mb, *mode: [sys.executable, str(STUB), comp, str(memory_mb), *mode])
        yield str(path), False
    rosetta.close()


def check_files(files, out, names, real, bounds):
    """Exactly names; on the real component each image decodes within its
    bound (bounds: {name: (max longest side, square?)})."""
    assert sorted(f.relative_to(out).as_posix() for f, _ in files) == names
    assert sorted(p.relative_to(out).as_posix() for p in out.rglob("*") if p.is_file()) == names
    for f, mime in files:
        assert mime == rosetta._mime(f.name)
        if not real:
            continue
        if f.suffix == ".json":
            assert isinstance(json.loads(f.read_bytes()), dict)
            continue
        with Image.open(f) as im:
            im.load()
            assert im.format == {"jpg": "JPEG", "png": "PNG"}[f.suffix[1:]]
            limit, square = bounds.get(f.name, bounds["*"])
            assert max(im.size) <= limit, (f.name, im.size)
            if square:
                assert im.size == (limit, limit), (f.name, im.size)


def test_capabilities_advertise_targets(settings, component):
    """revit and preview always (519ec66 and later); maps from 278eab3, which
    the stub models."""
    comp, real = component
    targets = rosetta.material_targets(rosetta.capabilities(comp, settings))
    expected = [("revit", "preview"), ("revit", "preview", "maps")] if real else [("revit", "preview", "maps")]
    assert targets in expected


def needs_maps(settings, comp, real):
    if real and "maps" not in rosetta.material_targets(rosetta.capabilities(comp, settings)):
        pytest.skip("this rosetta component has no materialExport.maps (278eab3 and later)")


def check_maps(files, src, out, names):
    """Exactly names; each map is a top-tier texture of the package, byte for
    byte; maps.json is a JSON object."""
    check_files(files, out, names, False, {})
    with zipfile.ZipFile(src) as z:
        textures = set(z.namelist())
    top = TIERS["2k"]
    for f, _ in files:
        if f.name == "maps.json":
            assert isinstance(json.loads(f.read_bytes()), dict)
            continue
        assert f"textures/{hashlib.sha256(f.read_bytes()).hexdigest()}{f.suffix}" in textures, f.name
        with Image.open(f) as im:
            assert im.size == (top, top), (f.name, im.size)
    return {f.name: hashlib.sha256(f.read_bytes()).hexdigest() for f, _ in files if f.suffix != ".json"}


@pytest.mark.parametrize("slots", list(MAPS), ids=lambda s: "+".join(s) or "base")
def test_maps_files_by_material(settings, component, tmp_path, slots):
    comp, real = component
    needs_maps(settings, comp, real)
    src, root, out = package(tmp_path, (("OAK-NATURAL", "Oak", slots),))
    names = rosetta.material_names(comp, settings, src, root, out, "maps", TIMEOUT)
    assert names == MAPS[slots] and not any(out.iterdir())
    files = rosetta.material_export(comp, settings, src, root, out, "maps", 512, TIMEOUT)
    check_maps(files, src, out, MAPS[slots])


def test_maps_ignore_max_px(settings, component, tmp_path):
    """maps copies the top tier whatever max_px is: the same bytes at 64 and 2048."""
    comp, real = component
    needs_maps(settings, comp, real)
    slots = ("roughness", "normal")
    src, root, out = package(tmp_path, (("OAK-NATURAL", "Oak", slots),))
    small = check_maps(rosetta.material_export(comp, settings, src, root, out, "maps", 64, TIMEOUT), src, out,
                       MAPS[slots])
    big_out = tmp_path / "big"
    big_out.mkdir()
    big = check_maps(rosetta.material_export(comp, settings, src, root, big_out, "maps", 2048, TIMEOUT), src,
                     big_out, MAPS[slots])
    assert small == big


def test_maps_failures_are_permanent(settings, component, tmp_path):
    """maps reads the package as the other targets do: a missing texture is the file's fault."""
    comp, real = component
    needs_maps(settings, comp, real)
    src, root, out = package(tmp_path, (("OAK-NATURAL", "Oak", ("roughness",)),), missing=("roughness",))
    with pytest.raises(PermanentFailure, match=r"^this material package can't be read: missing required input "):
        rosetta.material_export(comp, settings, src, root, out, "maps", 512, TIMEOUT)
    assert not any(out.iterdir())


@pytest.mark.parametrize("slots", list(REVIT), ids=lambda s: "+".join(s) or "base")
def test_revit_files_by_material(settings, component, tmp_path, slots):
    comp, real = component
    src, root, out = package(tmp_path, (("OAK-NATURAL", "Oak", slots),))
    names = rosetta.material_names(comp, settings, src, root, out, "revit", TIMEOUT)
    assert names == REVIT[slots] and not any(out.iterdir())
    files = rosetta.material_export(comp, settings, src, root, out, "revit", 128, TIMEOUT)
    check_files(files, out, REVIT[slots], real, {"*": (128, False)})


def test_loose_usda_package(request, settings, component, tmp_path):
    """material.usda with its textures/ staged beside it, as a rule matching
    the unpacked form would stage them."""
    comp, real = component
    if real:
        request.applymarker(pytest.mark.xfail(reason="rosetta 519ec66 reads a loose usda's textures as empty "
                                              "(texture bytes cannot be empty)", strict=False))
    src, root, out = package(tmp_path, (("OAK-NATURAL", "Oak", ("roughness", "normal")),), packed=False)
    files = rosetta.material_export(comp, settings, src, root, out, "revit", 64, TIMEOUT)
    check_files(files, out, REVIT[("roughness", "normal")], real, {"*": (64, False)})


def test_loose_usda_failure_is_not_permanent(settings, component, tmp_path):
    """Whatever the component makes of a loose usda, a failure there is not
    the file's fault: ordinary back-off, rosetta's own words."""
    comp, _ = component
    src, root, out = package(tmp_path, (("OAK-NATURAL", "Oak", ("roughness",)),), packed=False)
    try:
        rosetta.material_export(comp, settings, src, root, out, "revit", 64, TIMEOUT)
    except ValueError as exc:
        # 519ec66: "operation.unsupported: materialExport reads usd-toolbox
        # material packages (…): invalid USD input: …: texture bytes cannot be empty"
        assert not isinstance(exc, PermanentFailure)
        assert not str(exc).startswith(("this file is not", "this material package"))


def test_memory_cap_is_transient(settings, component, tmp_path, monkeypatch):
    """An export over the host's memory cap fails as an ordinary (retryable)
    failure, never a permanent one."""
    comp, real = component
    if not real:
        pytest.skip("the real component's memory use")
    monkeypatch.setitem(TIERS, "2k", 2048)  # 2048 px maps, so the export needs real memory
    capped = dataclasses.replace(settings, model_memory_mb=MEMORY_CAP_TEST_MB)
    src, root, out = package(tmp_path, (("OAK-NATURAL", "Oak", ("roughness", "normal", "height")),))
    with pytest.raises(ValueError) as caught:
        rosetta.material_export(comp, capped, src, root, out, "revit", 2048, TIMEOUT)
    assert not isinstance(caught.value, PermanentFailure)
    assert "minimum size" not in str(caught.value)  # it ran out mid-export, not at instantiation
    rosetta.close()


@pytest.mark.parametrize("max_px", [64, 2048])
def test_preview_files(settings, component, tmp_path, max_px):
    comp, real = component
    src, root, out = package(tmp_path, (("OAK-NATURAL", "Oak", ("roughness",)),))
    assert rosetta.material_names(comp, settings, src, root, out, "preview", TIMEOUT) == PREVIEW
    files = rosetta.material_export(comp, settings, src, root, out, "preview", max_px, TIMEOUT)
    # preview.jpg: a min(maxPx, 1024) square; swatch.jpg: longest edge <= maxPx.
    check_files(files, out, PREVIEW, real, {"preview.jpg": (min(max_px, 1024), True), "*": (max_px, False)})


@pytest.mark.parametrize("case,code", [
    # rosetta 519ec66 answers these with request.invalid and operation.unsupported,
    # not material.ambiguous / material.texture_missing.
    ("two", "^request.invalid: the package holds several materials"),
    ("missing", r"^this material package can't be read: missing required input `textures/[0-9a-f]{64}\.png`$")])
def test_material_failures_are_permanent(settings, component, tmp_path, case, code):
    comp, _ = component
    if case == "two":
        src, root, out = package(tmp_path, (("OAK-NATURAL", "Oak", ()), ("WALNUT-DARK", "Walnut", ())))
    else:
        src, root, out = package(tmp_path, (("OAK-NATURAL", "Oak", ("roughness",)),), missing=("roughness",))
    with pytest.raises(PermanentFailure, match=code):
        rosetta.material_export(comp, settings, src, root, out, "revit", 512, TIMEOUT)
    assert not any(out.iterdir())


def test_not_a_package(settings, component, tmp_path):
    """A plain USD material (no usd-toolbox manifest): permanent, plainly worded."""
    comp, _ = component
    root = tmp_path / "inputs"
    (root / "source").mkdir(parents=True)
    src = root / "source/plain.usda"
    src.write_text('#usda 1.0\n(\n    defaultPrim = "Oak"\n)\n\ndef Material "Oak"\n{\n}\n')
    out = tmp_path / "output"
    out.mkdir()
    with pytest.raises(PermanentFailure, match="^this file is not a material package$"):
        rosetta.material_export(comp, settings, src, root, out, "revit", 512, TIMEOUT)
