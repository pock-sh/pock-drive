"""Material library ops: magick.negate / magick.grayscale, and rosetta's
material export through a stub host in the entry shapes of rosetta d24d71a.
test_material_component.py runs the same exports against a real component."""

import dataclasses
import hashlib
import io
import json
import struct
import sys
import time
import types
import uuid
import zlib
from datetime import datetime, timezone
from pathlib import Path

import pytest
from PIL import Image
from psycopg.types.json import Jsonb

from conftest import needs
from drive_worker.transforms import PermanentFailure, magick, manifest, rosetta
from test_transforms import enqueue, execute, providers, rgba16_png, source, step, storage  # noqa: F401

STUB = Path(__file__).with_name("rosetta_stub.py")
FILES = {"base_color.jpg": "base", "glossiness.png": "gloss", "bump.png": "bump", "revit-material.json": "{}"}


# ImageMagick


def gray16_png(path, width, height, value):
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    data = zlib.compress((b"\0" + struct.pack(">H", value) * width) * height)
    header = struct.pack(">IIBBBBB", width, height, 16, 0, 0, 0, 0)
    path.write_bytes(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header) + chunk(b"IDAT", data) + chunk(b"IEND", b""))
    return path


def image(tmp_path, mode, size, color, fmt="PNG", name=None):
    path = tmp_path / (name or f"{mode}-{uuid.uuid4().hex[:6]}.{fmt.lower()}")
    Image.new(mode, size, color).save(path, fmt, **({"quality": 100} if fmt == "JPEG" else {}))
    return path


def run(op, settings, src, tmp_path):
    work = tmp_path / uuid.uuid4().hex
    work.mkdir()
    out, mime = magick.convert(op, {"format": "png", **settings}, src, work, magick.TIMEOUT)
    with Image.open(out) as im:
        im.load()
        return im, mime


@needs("magick")
def test_negate_rgb_and_alpha_untouched(tmp_path):
    # ImageMagick may write a few-colour PNG as a palette: compare decoded pixels.
    im, mime = run("magick.negate", {}, image(tmp_path, "RGBA", (4, 2), (10, 100, 200, 128)), tmp_path)
    assert mime == "image/png" and set(im.convert("RGBA").getdata()) == {(245, 155, 55, 128)}
    im, _ = run("magick.negate", {}, image(tmp_path, "RGB", (4, 2), (0, 1, 255)), tmp_path)
    assert im.mode != "L" and set(im.convert("RGB").getdata()) == {(255, 254, 0)}


@needs("magick")
def test_negate_greyscale_16_bit_stays_greyscale(tmp_path):
    im, _ = run("magick.negate", {}, gray16_png(tmp_path / "rough.png", 4, 2, 0x1234), tmp_path)
    assert im.mode in ("I;16", "I") and set(im.getdata()) == {0xFFFF - 0x1234}


@needs("magick")
def test_negate_one_channel(tmp_path):
    # Roughness packed in G of an ORM map, as glossiness.
    im, _ = run("magick.negate", {"channel": "g"}, image(tmp_path, "RGBA", (4, 2), (10, 100, 200, 128)), tmp_path)
    assert im.mode == "L" and set(im.getdata()) == {155}
    src = tmp_path / "rgba16.png"
    rgba16_png(src, 4, 2, 2)  # every pixel 0x1234, 0x5678, 0x9abc, 0xffff
    im, _ = run("magick.negate", {"channel": "b"}, src, tmp_path)
    assert im.mode in ("I;16", "I") and set(im.getdata()) == {0xFFFF - 0x9ABC}


@needs("magick")
@pytest.mark.parametrize("channel,expected", [("luminance", 88), ("r", 10), ("g", 100), ("b", 200), ("a", 128)])
def test_grayscale_channels(tmp_path, channel, expected):
    # Rec. 709 luma: 0.2126*10 + 0.7152*100 + 0.0722*200 = 88.09
    im, _ = run("magick.grayscale", {"channel": channel},
                image(tmp_path, "RGBA", (4, 2), (10, 100, 200, 128)), tmp_path)
    assert im.mode == "L" and set(im.getdata()) == {expected}


@needs("magick")
def test_grayscale_defaults_16_bit_opaque_alpha_and_jpeg(tmp_path):
    src = tmp_path / "rgba16.png"
    rgba16_png(src, 4, 2, 2)
    im, _ = run("magick.grayscale", {"channel": "g"}, src, tmp_path)
    assert im.mode in ("I;16", "I") and set(im.getdata()) == {0x5678}
    im, _ = run("magick.grayscale", {"channel": "a"}, image(tmp_path, "RGB", (4, 2), (1, 2, 3)), tmp_path)
    assert set(im.getdata()) == {255}  # no alpha channel: opaque
    im, mime = run("magick.grayscale", {"format": "jpg"}, image(tmp_path, "RGB", (4, 2), (10, 100, 200)), tmp_path)
    assert (mime, im.format, im.mode) == ("image/jpeg", "JPEG", "L") and set(im.getdata()) == {88}


@needs("magick")
def test_cmyk_jpeg_read_as_srgb(tmp_path):
    """Each op reads CMYK as sRGB, like magick.convert. The ops convert in
    their own command, and ImageMagick builds round that conversion
    differently (the CI image's ImageMagick 7 gave (117,132,147) negated where
    this Mac's Homebrew build gave (117,133,148)), so compare within 2."""
    src = image(tmp_path, "CMYK", (8, 8), (25, 51, 76, 102), "JPEG")
    srgb, _ = run("magick.convert", {}, src, tmp_path)
    pixel, = set(srgb.convert("RGB").getdata())

    def near(found, expected):
        return all(abs(a - b) <= 2 for a, b in zip(found, expected, strict=True))

    im, _ = run("magick.negate", {}, src, tmp_path)
    negated, = set(im.convert("RGB").getdata())
    assert near(negated, [255 - v for v in pixel])
    im, _ = run("magick.grayscale", {"channel": "r"}, src, tmp_path)
    red, = set(im.getdata())
    assert im.mode == "L" and near([red], [pixel[0]])


@needs("magick")
def test_built_in_resize_and_first_frame_only(tmp_path):
    im, _ = run("magick.negate", {"max_px": 16, "format": "jpg"}, image(tmp_path, "RGB", (64, 32), (0, 0, 0)), tmp_path)
    assert im.size == (16, 8)
    im, _ = run("magick.grayscale", {"max_px": 128}, image(tmp_path, "RGB", (64, 32), (0, 0, 0)), tmp_path)
    assert im.size == (64, 32)  # shrinks only
    pages = tmp_path / "pages.tiff"
    first, second = Image.new("RGB", (4, 4), (0, 0, 0)), Image.new("RGB", (4, 4), (255, 255, 255))
    first.save(pages, "TIFF", save_all=True, append_images=[second])
    im, _ = run("magick.negate", {}, pages, tmp_path)
    assert set(im.convert("RGB").getdata()) == {(255, 255, 255)}


@needs("magick")
@pytest.mark.parametrize("op,settings,message", [
    ("magick.negate", {"channel": "luminance2"}, "channel"),
    ("magick.grayscale", {"channel": "all"}, "channel"),
    ("magick.negate", {"max_px": 8}, "max_px"),
    ("magick.grayscale", {"max_px": 9000}, "max_px"),
])
def test_invalid_settings(tmp_path, op, settings, message):
    with pytest.raises(ValueError, match=message):
        run(op, settings, image(tmp_path, "RGB", (4, 4), (0, 0, 0)), tmp_path)


def test_existing_magick_arguments_unchanged():
    tail = ["-strip", "-define", "png:exclude-chunk=date,time", "-quality", "85", "o.png"]
    assert magick._arguments("magick.resize", 512, 85, "o.png") == ["image[0]", "-resize", "512x512>", *tail]
    assert magick._arguments("magick.convert", None, 85, "o.png") == ["image[0]", *tail]
    assert magick.RECIPE_VERSION == "magick.convert/2"


@needs("magick", "ffmpeg")
def test_negate_through_executor(conn, ctx, providers, make_file):  # noqa: F811
    ops = {op["id"]: op for op in manifest.providers(ctx.settings)["magick"]["manifest"]["operations"]}
    assert ops["magick.negate"]["settings"]["required"] == ["format"]
    assert ops["magick.grayscale"]["settings"]["properties"]["channel"]["enum"] == ["luminance", "r", "g", "b", "a"]
    stream = io.BytesIO()
    Image.new("RGB", (40, 20), (0, 60, 0)).save(stream, "PNG")
    s = step(providers, "magick.negate", [source(make_file("roughness.png", stream.getvalue()))],
             {"format": "png", "channel": "g", "max_px": 20})
    execute(conn, ctx, [s])
    entry, = conn.execute("SELECT outputs FROM transform_results WHERE key=%s", (s["key"],)).fetchone()[0]
    data = ctx.storage.get_bytes(f"transforms/objects/{entry['sha256'][:2]}/{entry['sha256'][2:4]}/{entry['sha256']}",
                                 entry["size"])
    with Image.open(io.BytesIO(data)) as im:
        assert (im.mode, im.size, set(im.getdata())) == ("L", (20, 10), {195})


# rosetta: capability gate and the rosetta-material provider


ORIGINAL_DIGESTS = {
    # rosetta.digest before material export existed (git 8f03548), per component hash.
    "00" * 32: "55fa023c7f112c8f40318db9055fa5a6ba614c9040924b996c0f08b55af152ff",
    "596c2d5c7b01fd9fb3c58494ab22f75d2fc563f24560810b2accd155018958bd":
        "3d94db69a56e5978f80c7c4823bd952141f53c266aba609e5532df5cecc04a94",
}


@pytest.mark.parametrize("component_hash", list(ORIGINAL_DIGESTS))
def test_convert_digest_is_mains(component_hash):
    assert rosetta.digest(component_hash) == ORIGINAL_DIGESTS[component_hash]
    digests = {rosetta.material_digest(component_hash, t)
               for t in (("revit",), ("revit", "preview"), ("preview",), ("revit", "preview", "maps"))}
    assert len(digests) == 4 and ORIGINAL_DIGESTS[component_hash] not in digests


@pytest.fixture
def component(tmp_path, monkeypatch):
    """A stub component: set_config(ops=[...], index=N, capabilities=..., capabilitiesFailures=N)."""
    path = tmp_path / "stub.wasm"

    def set_config(**config):
        path.write_text(json.dumps({"ops": ["convert", "materialExport.revit", "materialExport.preview"], **config}))
        manifest.providers.cache_clear()

    set_config()
    monkeypatch.setattr(rosetta, "_command",
                        lambda comp, memory_mb, *mode: [sys.executable, str(STUB), comp, str(memory_mb), *mode])
    monkeypatch.setattr(manifest, "rosetta_component", lambda settings: settings.rosetta_wasm)
    monkeypatch.setattr(manifest, "MATERIAL_BACKOFF", 0.05)
    monkeypatch.setattr(manifest, "REFRESH_SECONDS", 0.2)
    yield path, set_config
    rosetta.close()
    manifest.providers.cache_clear()


def stub_settings(settings, path):
    return dataclasses.replace(settings, rosetta_wasm=str(path), providers=("rosetta",))


def material_provider(settings, path, wait=30):
    return manifest.providers(stub_settings(settings, path), wait=wait).get(manifest.MATERIAL_PROVIDER)


def asked(path):
    log = Path(str(path) + ".capabilities")
    return len(log.read_text().splitlines()) if log.exists() else 0


def test_capability_gate(settings, component):
    path, set_config = component
    sha = hashlib.sha256(path.read_bytes()).hexdigest()
    available = manifest.providers(stub_settings(settings, path), wait=30)
    assert set(available) == {"rosetta", manifest.MATERIAL_PROVIDER}
    convert = available["rosetta"]
    assert [op["id"] for op in convert["manifest"]["operations"]] == ["rosetta.convert"]
    material = available[manifest.MATERIAL_PROVIDER]
    ops = {op["id"]: op for op in material["manifest"]["operations"]}
    assert list(ops) == ["rosetta.material_export", "rosetta.material_files"]
    assert material["digest"] == rosetta.material_digest(sha, ("revit", "preview"))
    export, names = ops["rosetta.material_export"], ops["rosetta.material_files"]
    assert export["inputs"] == names["inputs"] == [{"name": "in", "kind": "usd", "set": False},
                                                   {"name": "deps", "kind": "any", "set": True}]
    assert export["outputs"] == [{"name": "files", "kind": "any", "set": True}]
    assert names["outputs"] == [{"name": "list", "kind": "json", "set": False}]
    target = {"type": "string", "enum": ["revit", "preview"], "default": "revit"}
    assert export["settings"]["properties"] == {
        "target": target, "max_px": {"type": "integer", "minimum": 64, "maximum": 2048, "default": 512}}
    # The probe's settings, and so its key, carry the target (names differ per
    # target) but never max_px (they do not differ by size).
    assert names["settings"]["properties"] == {"target": target}
    assert all(op["class"] == "inline" and op["deterministic"] for op in ops.values())
    assert export["memory_mb"] == settings.model_memory_mb

    # Any target change moves only the material digest: rosetta.convert keys
    # stay the ones main gives this component.
    for advertised, enum in ((["materialExport.revit"], ["revit"]),
                             (["materialExport.preview", "materialExport.revit"], ["revit", "preview"]),
                             (["materialExport.preview"], ["preview"]),
                             (["materialExport.revit", "materialExport.sketchup"], ["revit"]),
                             (["materialExport.maps", "materialExport.preview", "materialExport.revit"],
                              ["revit", "preview", "maps"]),
                             (["materialExport.maps"], ["maps"])):
        set_config(ops=["convert", *advertised])
        available = manifest.providers(stub_settings(settings, path), wait=30)
        sha = hashlib.sha256(path.read_bytes()).hexdigest()
        assert available["rosetta"]["digest"] == rosetta.digest(sha)
        material = available[manifest.MATERIAL_PROVIDER]
        for op in material["manifest"]["operations"]:
            assert op["settings"]["properties"]["target"] == {"type": "string", "enum": enum, "default": enum[0]}
        assert material["digest"] == rosetta.material_digest(sha, tuple(enum))


@pytest.mark.parametrize("ops", [["convert"], ["convert", "materialExport"]])
def test_answered_without_material(settings, component, ops, caplog):
    """Today's pinned component, or a bare op with no target: asked once,
    no rosetta-material, rosetta unchanged."""
    path, set_config = component
    set_config(ops=ops)
    caplog.set_level("INFO")
    available = manifest.providers(stub_settings(settings, path), wait=30)
    assert list(available) == ["rosetta"]
    assert available["rosetta"]["digest"] == rosetta.digest(hashlib.sha256(path.read_bytes()).hexdigest())
    time.sleep(0.5)
    assert asked(path) == 1
    assert any("has no materialExport target" in r.message for r in caplog.records)


@pytest.mark.parametrize("failure", ["crash", "garbage", "hang"])
def test_could_not_ask_registers_nothing_and_retries(conn, settings, component, monkeypatch, caplog, failure):
    """A failed capabilities call is not "no material export": no
    rosetta-material row is written, rosetta's row is main's, and the worker
    keeps asking in the background until the component answers."""
    path, set_config = component
    monkeypatch.setattr(rosetta, "CAPABILITIES_TIMEOUT", 1)
    set_config(capabilities=failure, capabilitiesFailures=4)
    s = stub_settings(settings, path)
    assert material_provider(settings, path, wait=10) is None
    manifest.register(conn, s, started_at=datetime.now(timezone.utc))
    rows = dict(conn.execute("SELECT id,digest FROM transform_providers").fetchall())
    assert manifest.MATERIAL_PROVIDER not in rows
    assert rows["rosetta"] == rosetta.digest(hashlib.sha256(path.read_bytes()).hexdigest())
    deadline = time.monotonic() + 30
    while (provider := manifest.providers(s).get(manifest.MATERIAL_PROVIDER)) is None:
        assert time.monotonic() < deadline, "never recovered"
        time.sleep(0.05)
    assert asked(path) == 5 and provider["digest"] == rosetta.material_digest(
        hashlib.sha256(path.read_bytes()).hexdigest(), ("revit", "preview"))
    errors = [r for r in caplog.records if r.levelname == "ERROR" and "rosetta-material NOT registered" in r.message]
    assert len(errors) == 1
    # The first heartbeat after the answer registers it (a claim: this worker never had it).
    manifest.register(conn, s, heartbeat=True, started_at=datetime.now(timezone.utc))
    assert conn.execute("SELECT digest FROM transform_providers WHERE id=%s",
                        (manifest.MATERIAL_PROVIDER,)).fetchone() == (provider["digest"],)


def test_unexpected_error_keeps_the_thread_asking(settings, component, monkeypatch, caplog):
    """A bug in the capabilities path (not CapabilitiesUnknown) is logged and
    retried like a failed call; the background thread never dies silently."""
    path, _ = component
    real, calls = manifest._ask_material, []

    def flaky(settings_, base):
        calls.append(1)
        if len(calls) <= 2:
            raise KeyError("surprise")
        return real(settings_, base)

    monkeypatch.setattr(manifest, "_ask_material", flaky)
    s = stub_settings(settings, path)
    deadline = time.monotonic() + 30
    while manifest.providers(s).get(manifest.MATERIAL_PROVIDER) is None:
        assert time.monotonic() < deadline, "the thread stopped asking"
        time.sleep(0.05)
    assert len(calls) == 3
    assert sum("failed unexpectedly" in r.message and bool(r.exc_info) for r in caplog.records) == 2


def test_providers_is_one_dict(settings, component):
    """providers() hands back the same dict on every call, before and after
    rosetta-material joins, so an entry put in it stays (tests patch it)."""
    path, _ = component
    s = stub_settings(settings, path)
    first = manifest.providers(s)
    first["test"] = {"digest": "v"}
    assert manifest.providers(s, wait=30) is first
    assert manifest.MATERIAL_PROVIDER in first and first["test"] == {"digest": "v"}
    patched = {"digest": "patched"}
    first[manifest.MATERIAL_PROVIDER] = patched
    assert manifest.providers(s)[manifest.MATERIAL_PROVIDER] is patched  # joined once, never re-added


def test_capability_call_is_off_the_heartbeat_path(conn, settings, component, monkeypatch):
    path, set_config = component
    monkeypatch.setattr(rosetta, "CAPABILITIES_TIMEOUT", 5)
    set_config(capabilities="hang", capabilitiesFailures=1)
    s = stub_settings(settings, path)
    start = time.monotonic()
    manifest.register(conn, s, started_at=datetime.now(timezone.utc))
    manifest.register(conn, s, heartbeat=True, started_at=datetime.now(timezone.utc))
    assert time.monotonic() - start < 2  # the hung call is in the background


def other_worker(conn, digests, started="now()+interval '1 minute'", seen="now()"):
    conn.execute(f"INSERT INTO transform_workers (id,kinds,providers,started_at,seen_at) "
                 f"VALUES ('other',ARRAY['transform.inline'],%s,{started},{seen})", (Jsonb(digests),))


def row_digest(conn, name):
    found = conn.execute("SELECT digest FROM transform_providers WHERE id=%s", (name,)).fetchone()
    return found and found[0]


def test_registration_two_workers(conn, settings, component, caplog):
    path, _ = component
    s = stub_settings(settings, path)
    mine = material_provider(settings, path)["digest"]
    convert = manifest.providers(s)["rosetta"]["digest"]
    now = datetime.now(timezone.utc)
    name = manifest.MATERIAL_PROVIDER

    # A newer live worker (a rolling deploy's new image) registered another
    # digest: this older worker's startup, reconnect and heartbeat keep it.
    conn.execute("INSERT INTO transform_providers (id,digest,manifest) VALUES (%s,'newer','{}')", (name,))
    other_worker(conn, {name: "newer", "rosetta": convert})
    manifest.register(conn, s, started_at=now)
    manifest.register(conn, s, heartbeat=True, started_at=now)
    assert row_digest(conn, name) == "newer" and row_digest(conn, "rosetta") == convert
    assert sum("not registered from this worker" in r.message for r in caplog.records) == 1

    # The same digest from both: both refresh it.
    conn.execute("UPDATE transform_providers SET digest=%s,seen_at='epoch' WHERE id=%s", (mine, name))
    conn.execute("UPDATE transform_workers SET providers=%s WHERE id='other'", (Jsonb({name: mine}),))
    manifest.register(conn, s, heartbeat=True, started_at=now)
    assert conn.execute("SELECT digest,seen_at>now()-interval '1 minute' FROM transform_providers WHERE id=%s",
                        (name,)).fetchone() == (mine, True)

    # This worker is the newer one (it started after the other): its startup wins.
    conn.execute("UPDATE transform_providers SET digest='older' WHERE id=%s", (name,))
    conn.execute("UPDATE transform_workers SET providers=%s,started_at=now()-interval '1 hour' WHERE id='other'",
                 (Jsonb({name: "older"}),))
    manifest.register(conn, s, started_at=now)
    assert row_digest(conn, name) == mine
    # ...and the older worker's heartbeat (simulated: not this process's
    # digest, no claim) cannot take it back while the row is fresh.
    conn.execute("UPDATE transform_providers SET digest='older' WHERE id=%s", (name,))
    manifest.register(conn, s, heartbeat=True, started_at=now)
    assert row_digest(conn, name) == "older"  # a plain heartbeat never claims

    # The newer worker went away (not seen for 2 minutes): a claim takes over.
    conn.execute("UPDATE transform_workers SET providers=%s,started_at=now()+interval '1 minute',"
                 "seen_at=now()-interval '3 minutes' WHERE id='other'", (Jsonb({name: "older"}),))
    manifest.register(conn, s, started_at=now)
    assert row_digest(conn, name) == mine


def test_late_material_does_not_overwrite_a_newer_worker(conn, settings, component, monkeypatch):
    """This worker registered without rosetta-material (the component could
    not be asked yet); meanwhile a newer worker registered it. When this
    worker's answer arrives, its first registration is a claim and loses."""
    path, set_config = component
    set_config(capabilities="crash", capabilitiesFailures=2)
    s = stub_settings(settings, path)
    now = datetime.now(timezone.utc)
    assert material_provider(settings, path, wait=10) is None
    manifest.register(conn, s, started_at=now)
    conn.execute("INSERT INTO transform_providers (id,digest,manifest) VALUES (%s,'newer','{}')",
                 (manifest.MATERIAL_PROVIDER,))
    other_worker(conn, {manifest.MATERIAL_PROVIDER: "newer"})
    deadline = time.monotonic() + 30
    while manifest.providers(s).get(manifest.MATERIAL_PROVIDER) is None:
        assert time.monotonic() < deadline
        time.sleep(0.05)
    manifest.register(conn, s, heartbeat=True, started_at=now)
    assert row_digest(conn, manifest.MATERIAL_PROVIDER) == "newer"


def test_lost_claim_and_restart_in_place(conn, settings, component, caplog):
    """A worker that lost its claim stops claiming on heartbeats: the row
    comes back to it only once the winner's row goes unseen for 5 minutes,
    or at its own reconnect. A worker restarted in place (same id, new
    process) claims at startup: its own earlier row never blocks it."""
    path, _ = component
    s = stub_settings(settings, path)
    mine = material_provider(settings, path)["digest"]
    name = manifest.MATERIAL_PROVIDER
    now = datetime.now(timezone.utc)
    conn.execute("INSERT INTO transform_providers (id,digest,manifest) VALUES (%s,'newer','{}')", (name,))
    other_worker(conn, {name: "newer"})
    manifest.register(conn, s, heartbeat=True, started_at=now)  # first try: a claim, and it loses
    assert row_digest(conn, name) == "newer"
    # The winner stops (not live), but its row is fresh: heartbeats leave it.
    conn.execute("UPDATE transform_workers SET seen_at=now()-interval '3 minutes' WHERE id='other'")
    manifest.register(conn, s, heartbeat=True, started_at=now)
    assert row_digest(conn, name) == "newer"
    # Unseen for 5 minutes: the next heartbeat takes it.
    conn.execute("UPDATE transform_providers SET seen_at=now()-interval '6 minutes' WHERE id=%s", (name,))
    manifest.register(conn, s, heartbeat=True, started_at=now)
    assert row_digest(conn, name) == mine
    # ...and a reconnect claims at once.
    conn.execute("UPDATE transform_providers SET digest='newer' WHERE id=%s", (name,))
    manifest.register(conn, s, started_at=now)
    assert row_digest(conn, name) == mine
    assert sum("not registered from this worker" in r.message for r in caplog.records) == 1

    # Restart in place: this worker id's previous process (started earlier,
    # still within its last heartbeat) advertised 'old'; the new process
    # (empty _claimed, later started_at) claims at startup.
    conn.execute("DELETE FROM transform_workers")
    conn.execute("UPDATE transform_providers SET digest='old' WHERE id=%s", (name,))
    conn.execute("INSERT INTO transform_workers (id,kinds,providers,started_at,seen_at) "
                 "VALUES (%s,ARRAY['transform.inline'],%s,now()-interval '1 hour',now())",
                 (s.worker_id, Jsonb({name: "old"})))
    manifest._claimed.clear()
    manifest.register(conn, s, started_at=datetime.now(timezone.utc))
    assert row_digest(conn, name) == mine


@needs("magick")
def test_magick_digest_covers_its_operations(settings):
    ops = manifest._magick(settings)["manifest"]["operations"]
    base = manifest._with_operations("d", ops)
    assert manifest._with_operations("d", ops[:2]) != base  # an image without negate/grayscale
    changed = json.loads(json.dumps(ops))
    changed[2]["settings"]["properties"]["channel"]["enum"].append("x")
    assert manifest._with_operations("d", changed) != base
    limits = json.loads(json.dumps(ops))
    for op in limits:
        op["memory_mb"], op["timeout_seconds"], op["class"] = 1, 1, "dedicated"
    assert manifest._with_operations("d", limits) == base  # deployment limits stay out


def test_supported_reads_partial_targets():
    class Host:
        def capabilities(self, fmt):
            return {"formats": [{"available": True, "format": fmt, "operations": {
                "convert.glb": {"state": "supported"}, "materialExport.revit": {"state": "partial"},
                "materialExport.preview": {"state": "unsupported"}, "materialExport.x": "partial"}}]}
    ops = rosetta._supported(Host())
    assert "materialExport.revit" in ops and "materialExport.preview" not in ops and "materialExport.x" not in ops
    assert rosetta.material_targets(ops) == ("revit",)


def test_execute_rejects_unadvertised_target(settings, tmp_path):
    src = tmp_path / "a.usda"
    src.write_text("#usda 1.0\n")
    step_ = {"op": "rosetta.material_export", "settings": {"target": "preview"}}
    ctx = types.SimpleNamespace(settings=settings, stopping=None)
    with pytest.raises(ValueError, match="target must be one of the component's: revit"):
        rosetta.execute("c", step_, {"in": [src]}, tmp_path, tmp_path, ctx, 5, targets=("revit",))


@pytest.mark.parametrize("op", ["rosetta.material_export", "rosetta.material_files"])
def test_maps_needs_the_capability(settings, component, tmp_path, op):
    """A component without materialExport.maps (519ec66, the stub's default):
    both ops refuse target maps before asking it, and its digest is the one
    the worker gave it before maps existed. With the capability, maps reaches
    the component like any target."""
    path, set_config = component
    ctx = types.SimpleNamespace(settings=settings, stopping=None)
    src, root, out = scene(tmp_path / "old", {"write": {"base_color.jpg": "b", "maps.json": "{}"}})
    old = material_provider(settings, path)
    assert old["digest"] == rosetta.material_digest(hashlib.sha256(path.read_bytes()).hexdigest(),
                                                    ("revit", "preview"))
    maps = {"op": op, "settings": {"target": "maps"}}
    with pytest.raises(ValueError, match="^target must be one of the component's: revit, preview$") as caught:
        old["execute"](maps, {"in": [src]}, root, out, ctx, 10)
    assert not isinstance(caught.value, PermanentFailure)
    assert not Path(str(path) + ".log").exists() and not any(out.iterdir())

    set_config(ops=["convert", "materialExport.revit", "materialExport.preview", "materialExport.maps"])
    new = material_provider(settings, path)
    enum = new["manifest"]["operations"][0]["settings"]["properties"]["target"]["enum"]
    assert enum == ["revit", "preview", "maps"] and new["digest"] != old["digest"]
    result = new["execute"](maps, {"in": [src]}, root, out, ctx, 10)
    request = requests(path)[-1]["request"]["tasks"][0]["request"]
    if op == "rosetta.material_files":
        assert json.loads(result["list"][0][0].read_bytes()) == ["base_color.jpg", "maps.json"]
        assert request == {"target": "maps", "maxPx": 512, "listOnly": True}
    else:
        assert [(f.name, mime) for f, mime in result["files"]] == [("base_color.jpg", "image/jpeg"),
                                                                    ("maps.json", "application/json")]
        assert request == {"target": "maps", "maxPx": 512}


def test_maps_unadvertised_answer_is_ordinary(settings, component, tmp_path):
    """Asked for maps anyway (a stale capability answer), a component without
    it says operation.unsupported in other words than a package problem: an
    ordinary failure, never the file's fault."""
    path, _ = component
    with pytest.raises(ValueError, match="no materialExport for target 'maps'") as caught:
        export(settings, path, tmp_path, {"write": {"base_color.jpg": "b"}}, target="maps")
    assert not isinstance(caught.value, PermanentFailure)


# rosetta: the host round trip


def scene(tmp_path, scenario, name="chair.usda"):
    root = tmp_path / "inputs"
    (root / "source/maps").mkdir(parents=True, exist_ok=True)
    (root / "source/maps/roughness.png").write_bytes(b"map")
    src = root / "source" / name
    src.write_text("#usda 1.0\n# scenario: " + json.dumps(scenario) + "\n")
    out = tmp_path / "output"
    out.mkdir(exist_ok=True)
    return src, root, out


def export(settings, path, tmp_path, scenario, timeout=10, target="revit", **kw):
    src, root, out = scene(tmp_path, scenario)
    return rosetta.material_export(str(path), settings, src, root, out, target, kw.get("max_px", 512), timeout), out


def requests(path):
    return [json.loads(line) for line in Path(str(path) + ".log").read_text().splitlines()]


def sha(text):
    return hashlib.sha256(text.encode()).hexdigest()


def test_export_names_mimes_and_request(settings, component, tmp_path):
    path, set_config = component
    set_config(index=3)  # the directory is read from the entry, never assumed
    files, out = export(settings, path, tmp_path, {"write": {**FILES, "maps/extra.png": "x"}}, max_px=2048)
    assert [(f.relative_to(out).as_posix(), mime) for f, mime in files] == [
        ("base_color.jpg", "image/jpeg"), ("bump.png", "image/png"), ("glossiness.png", "image/png"),
        ("maps/extra.png", "image/png"), ("revit-material.json", "application/json")]
    assert (out / "glossiness.png").read_text() == "gloss"
    call, = requests(path)
    assert call["request"] == {"open": {"resolveDependencies": True},
                               "tasks": [{"op": "materialExport", "request": {"target": "revit", "maxPx": 2048}}]}
    assert call["memory_bytes"] == settings.model_memory_mb << 20 and call["timeout"] == 10
    assert call["source"] == "source/chair.usda" and "source/maps/roughness.png" in call["staged"]


def test_real_entry_shape(settings, component, tmp_path):
    """The d24d71a entry verbatim (report keys the worker does not read, a file
    entry with and without bytes/sha256) through the host's own parsing."""
    base = b"\xff\xd8 base"
    manifest_ = {"schema": "rosetta.derive.v1", "outputs": [{
        "task": "materialExport", "ok": True, "directory": "00-materialExport",
        "file": "00-materialExport/revit-material.json", "mime": "application/json", "bytes": 32921,
        "report": {"schema": "rosetta.revit-material.v1", "target": "revit", "maxPx": 512,
                   "material": {"id": "/Oak", "name": "Oak"}, "textureScaleMm": [1000, 1000], "repeat": True,
                   "slots": {}, "values": {}, "diagnostics": [],
                   "files": [{"path": "base_color.jpg", "bytes": len(base),
                              "sha256": hashlib.sha256(base).hexdigest(), "extra": 1},
                             {"path": "revit-material.json"}]}}]}
    directory, files = rosetta._files(manifest_)
    assert directory == "00-materialExport"
    assert files == [{"path": "base_color.jpg", "bytes": len(base), "sha256": hashlib.sha256(base).hexdigest()},
                     {"path": "revit-material.json"}]
    listing = {"outputs": [{"task": "materialExport", "ok": True, "directory": "01-materialExport", "bytes": 0,
                            "mime": "application/json", "report": {"listOnly": True, "files": [
                                {"path": "base_color.jpg"}, {"path": "revit-material.json"}]}}]}
    assert rosetta._files(listing) == ("01-materialExport", [{"path": "base_color.jpg"},
                                                             {"path": "revit-material.json"}])
    failed = {"outputs": [{"task": "materialExport", "ok": False, "error": {
        "schema": "rosetta.error.v1", "code": "material.ambiguous", "message": "2 materials"}}]}
    with pytest.raises(rosetta._ComponentError, match="material.ambiguous: 2 materials") as caught:
        rosetta._files(failed)
    assert caught.value.code == "material.ambiguous"


@pytest.mark.parametrize("list_only_file", [True, False])
def test_list_only(settings, component, tmp_path, list_only_file):
    path, set_config = component
    set_config(listOnlyFile=list_only_file)
    src, root, out = scene(tmp_path, {"write": FILES})
    names = rosetta.material_names(str(path), settings, src, root, out, "revit", 10)
    assert names == sorted(FILES) and not any(out.iterdir())
    assert requests(path)[0]["request"]["tasks"][0]["request"] == {"target": "revit", "maxPx": 512, "listOnly": True}


def test_two_targets(settings, component, tmp_path):
    path, set_config = component
    set_config(ops=["convert", "materialExport.revit", "materialExport.preview"])
    preview = {"preview.jpg": "p", "swatch.jpg": "s", "preview-material.json": "{}"}
    src, root, out = scene(tmp_path, {"write": preview})
    assert rosetta.material_names(str(path), settings, src, root, out, "preview", 10) == sorted(preview)
    files, out = export(settings, path, tmp_path / "p", {"write": preview}, target="preview")
    assert sorted((f.name, mime) for f, mime in files) == [
        ("preview-material.json", "application/json"), ("preview.jpg", "image/jpeg"), ("swatch.jpg", "image/jpeg")]
    files, _ = export(settings, path, tmp_path / "r", {"write": FILES})
    assert sorted(f.name for f, _ in files) == sorted(FILES)
    assert [r["request"]["tasks"][0]["request"]["target"] for r in requests(path)] == ["preview", "preview", "revit"]


@pytest.mark.parametrize("scenario,message", [
    ({"list": ["../evil.png"]}, "invalid rosetta output name"),
    ({"list": ["/etc/passwd"]}, "invalid rosetta output name"),
    ({"list": ["a/b/c.png"]}, "invalid rosetta output name"),
    ({"list": ["a\\b.png"]}, "invalid rosetta output name"),
    ({"list": ["C:/x.png"]}, "invalid rosetta output name"),
    ({"list": ["./a.png"]}, "invalid rosetta output name"),
    ({"list": ["bad\nname.png"]}, "invalid rosetta output name"),
    ({"list": ["x" * 256 + ".png"]}, "invalid rosetta output name"),
    ({"list": [7]}, "invalid rosetta output name"),
    ({"files": [{"bytes": 1}]}, "invalid rosetta output name"),
    ({"list": ["Base.png", "base.png"]}, "duplicate"),
    ({"list": ["maps", "maps/a.png"]}, "both a file and a folder"),
    ({"list": [f"{i}.png" for i in range(rosetta.MAX_FILES + 1)]}, "at most 256"),
    ({"directory": "../up", "write": FILES}, "invalid rosetta output directory"),
    ({"directory": None, "write": FILES}, "invalid rosetta output directory"),
    ({"directory": "", "write": FILES}, "invalid rosetta output directory"),
    ({"list": list(FILES)}, "directory missing"),
    ({"write": FILES, "list": [*FILES, "missing.png"]}, "different files"),
    ({"write": {**FILES, "unlisted.png": "x"}, "list": list(FILES)}, "different files"),
    ({"write": FILES, "symlink": {"link.png": "/etc/passwd"}, "list": [*FILES, "link.png"]}, "not a regular file"),
    ({"write": {"a.png": "abc"}, "files": [{"path": "a.png", "bytes": 4, "sha256": sha("abc")}]}, "reported 4"),
    ({"write": {"a.png": "abc"}, "files": [{"path": "a.png", "bytes": 3, "sha256": sha("abd")}]},
     "does not match its reported sha256"),
    ({"write": {"a.png": "abc"}, "files": [{"path": "a.png", "sha256": sha("abd")}]}, "reported sha256"),
    ({"write": {"a.png": "abc"}, "files": [{"path": "a.png", "sha256": "ABC"}]}, "invalid rosetta file entry"),
    ({"write": {"a.png": "abc"}, "files": [{"path": "a.png", "bytes": "3"}]}, "invalid rosetta file entry"),
    ({"write": {"a.png": "abc"}, "files": [{"path": "a.png", "bytes": True}]}, "invalid rosetta file entry"),
    ({"write": {"a.png": "abc", "b.png": "abc"}, "hardlink": {"b.png": "a.png"}}, "hard link"),
    ({"error": {"code": "operation.failed", "message": "boom"}}, "operation.failed: boom"),
    # An oversized answer from the host child: transient, and the host is replaced.
    ({"list": [f"{i:06d}-{'x' * 40}.png" for i in range(25000)]}, "rosetta response exceeds 1048576 bytes"),
])
def test_hostile_or_failed_exports(settings, component, tmp_path, scenario, message):
    path, _ = component
    with pytest.raises(ValueError, match=message) as caught:
        export(settings, path, tmp_path, scenario)
    assert not isinstance(caught.value, PermanentFailure)


def test_verified_files_pass(settings, component, tmp_path):
    path, _ = component
    files, _ = export(settings, path, tmp_path, {"write": {"a.png": "abc", "b.json": "{}"}, "files": [
        {"path": "a.png", "bytes": 3, "sha256": sha("abc")}, {"path": "b.json"}]})
    assert [f.read_text() for f, _ in files] == ["abc", "{}"]


PACKAGE = "materialExport reads usd-toolbox material packages (usdz or usda with olsyn_manifestJson): "
TEXTURE = "textures/" + "ab" * 32 + ".png"


@pytest.mark.parametrize("code,message,expected", [
    # The three failures that are the file's own, as rosetta 519ec66 words them.
    ("operation.unsupported", PACKAGE + "missing required input `customLayerData`",
     "this file is not a material package"),
    ("operation.unsupported", PACKAGE + f"missing required input `{TEXTURE}`",
     f"this material package can't be read: missing required input `{TEXTURE}`"),
    ("request.invalid", "the package holds several materials; name one with `material`",
     "request.invalid: the package holds several materials; name one with `material`"),
])
def test_package_problems_are_permanent(settings, component, tmp_path, code, message, expected):
    path, _ = component
    with pytest.raises(PermanentFailure) as caught:
        export(settings, path, tmp_path, {"error": {"code": code, "message": message}})
    assert str(caught.value) == expected
    src, root, out = scene(tmp_path / "list", {"error": {"code": code, "message": message}})
    with pytest.raises(PermanentFailure):
        rosetta.material_names(str(path), settings, src, root, out, "revit", 10)


@pytest.mark.parametrize("code,message", [
    # A loose usda with its textures beside it: 519ec66 cannot read it yet.
    # Not the file's fault, and not permanent.
    ("request.invalid", "texture bytes cannot be empty"),
    ("operation.failed", "texture bytes cannot be empty"),
    # The same codes for anything else: the host's request, or a component bug.
    ("request.invalid", "maxPx must be between 16 and 8192"),
    ("operation.unsupported", "no materialExport for target 'sketchup'"),
    ("operation.unsupported", PACKAGE + "missing required input `scene.usdc`"),
    ("operation.unsupported", PACKAGE.rstrip(": ")),
    # 519ec66 on a loose usda with its textures beside it.
    ("operation.unsupported", PACKAGE + "invalid USD input: materials.OAK.base_color.tiers.1k.bytes: "
                                        "texture bytes cannot be empty"),
    # rosetta documents these; 519ec66 did not return them for the cases above.
    ("material.package", "the package has no material"),
    ("material.ambiguous", "2 materials"),
    ("material.texture_missing", "textures/x.png"),
    ("material.decode", "bad png"),
    # Memory cap or deadline inside the component.
    ("limit.exceeded", "wasm trap: memory limit reached"),
])
def test_other_failures_are_ordinary(settings, component, tmp_path, code, message):
    path, _ = component
    with pytest.raises(ValueError) as caught:
        export(settings, path, tmp_path, {"error": {"code": code, "message": message}})
    assert not isinstance(caught.value, PermanentFailure)
    assert str(caught.value) == f"{code}: {message}"  # rosetta's words: nothing blames the file


def test_host_recipe_is_in_the_material_digest(monkeypatch):
    before = rosetta.material_digest("00" * 32, ("revit",))
    monkeypatch.setattr(rosetta, "HOST_RECIPE", rosetta.HOST_RECIPE + "-fixed")
    assert rosetta.material_digest("00" * 32, ("revit",)) != before
    assert rosetta.digest("00" * 32) == ORIGINAL_DIGESTS["00" * 32]


def test_max_px_cap(settings, tmp_path):
    src = tmp_path / "a.usda"
    src.write_text("#usda 1.0\n")
    ctx = types.SimpleNamespace(settings=settings, stopping=None)
    for max_px in (2049, 4096, 8192):
        step_ = {"op": "rosetta.material_export", "settings": {"target": "revit", "max_px": max_px}}
        with pytest.raises(ValueError, match=r"max_px must be an integer in \[64, 2048\]"):
            rosetta.execute("c", step_, {"in": [src]}, tmp_path, tmp_path, ctx, 5, targets=("revit",))


def test_export_byte_limit(settings, component, tmp_path):
    path, _ = component
    small = dataclasses.replace(settings, model_max_bytes=8)
    with pytest.raises(ValueError, match="exceeds the model byte limit"):
        export(small, path, tmp_path, {"write": {"a.png": "12345", "b.png": "6789"}})
    files, _ = export(small, path, tmp_path / "ok", {"write": {"a.png": "1234", "b.png": "5678"}})
    assert len(files) == 2


def test_trap_keeps_host_and_timeout_kills_it(settings, component, tmp_path):
    path, _ = component
    with pytest.raises(ValueError, match="memory limit") as caught:
        export(settings, path, tmp_path / "a", {"trap": "wasm trap: memory limit reached"})
    assert not isinstance(caught.value, PermanentFailure)  # a cap or deadline is not the input's fault
    proc = rosetta._slot.host[0]
    export(settings, path, tmp_path / "b", {"write": FILES})
    assert rosetta._slot.host[0] is proc  # a trap or error answer leaves the host serving
    start = time.monotonic()
    with pytest.raises(ValueError, match="timed out"):
        export(settings, path, tmp_path / "c", {"write": FILES, "sleep": 5}, timeout=1)
    assert time.monotonic() - start < 3
    assert proc.poll() is not None and not hasattr(rosetta._slot, "host")


def test_response_cap_replaces_the_host(settings, component, tmp_path):
    path, _ = component
    with pytest.raises(ValueError, match="exceeds 1048576 bytes"):
        export(settings, path, tmp_path / "a", {"list": [f"{i:06d}-{'x' * 40}.png" for i in range(25000)]})
    assert not hasattr(rosetta._slot, "host")
    files, _ = export(settings, path, tmp_path / "b", {"write": FILES})
    assert len(files) == len(FILES)


# rosetta: through the executor and the database


def material_step(digest, op, inputs, settings):
    s = step({"rosetta": digest}, op, inputs, settings)
    s["provider_id"] = manifest.MATERIAL_PROVIDER
    return s


@needs("magick", "ffmpeg")
def test_material_steps_through_executor(conn, ctx, component, make_file):
    path, _ = component
    ctx = dataclasses.replace(ctx, settings=dataclasses.replace(ctx.settings, rosetta_wasm=str(path)))
    assert manifest.providers(ctx.settings, wait=30).get(manifest.MATERIAL_PROVIDER)
    manifest.register(conn, ctx.settings)
    digest, = conn.execute("SELECT digest FROM transform_providers WHERE id=%s",
                           (manifest.MATERIAL_PROVIDER,)).fetchone()
    usd = make_file("chair.usda", b"#usda 1.0\n# scenario: " + json.dumps({"write": FILES}).encode() + b"\n")
    rough = make_file("roughness.png", b"map")
    inputs = [source(usd), source(rough, "source/maps/roughness.png", "deps")]
    names = material_step(digest, "rosetta.material_files", inputs, {"target": "revit"})
    names["probe_port"] = "list"
    files = material_step(digest, "rosetta.material_export", inputs, {"target": "revit", "max_px": 512})
    execute(conn, ctx, [names, files])
    listed, probe = conn.execute("SELECT outputs,probe_names FROM transform_results WHERE key=%s",
                                 (names["key"],)).fetchone()
    assert probe == {"list": sorted(FILES)} and [e["name"] for e in listed] == ["list"]
    entries, = conn.execute("SELECT outputs FROM transform_results WHERE key=%s", (files["key"],)).fetchone()
    assert sorted((e["name"], e["mime"], e["size"]) for e in entries) == sorted(
        ("files/" + name, rosetta._mime(name), len(text)) for name, text in FILES.items())

    def backoff(scenario):
        usd = make_file(f"{uuid.uuid4().hex}.usda", b"#usda 1.0\n# scenario: " + json.dumps(scenario).encode() + b"\n")
        bad = material_step(digest, "rosetta.material_export", [source(usd)], {})
        run, _ = execute(conn, ctx, [bad], "failed")
        error, = conn.execute("SELECT error FROM transform_runs WHERE id=%s", (run,)).fetchone()
        seconds, = conn.execute("SELECT extract(epoch FROM retry_after-failed_at) FROM transform_failures "
                                "WHERE key=%s", (bad["key"],)).fetchone()
        return error, float(seconds)

    error, seconds = backoff({"list": ["../x.png"]})
    assert "invalid rosetta output name" in error and seconds == 60
    error, seconds = backoff({"error": {"code": "material.package", "message": "the package has no material"}})
    assert error == "material.package: the package has no material" and seconds == 60
    error, seconds = backoff({"error": {"code": "operation.unsupported",
                                        "message": PACKAGE + "missing required input `customLayerData`"}})
    assert error == "this file is not a material package" and seconds == 30 * 86400
