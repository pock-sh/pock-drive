"""Gathering the files a USD scene references (sublayers, references,
payloads) from its drive folder, so rosetta can compose it: Kitchen_set and
other assemblies get a thumbnail and a GLB."""

from __future__ import annotations

import dataclasses
import os

import pytest

from conftest import add_job, job_row, run_next
from drive_worker.jobs import gather
from drive_worker.preview import model
from drive_worker.uuid7 import uuid7

ROSETTA = os.environ.get("DRIVE_TEST_ROSETTA_WASM", "")
needs_rosetta = pytest.mark.skipif(not os.path.exists(ROSETTA or "/nonexistent"), reason="set DRIVE_TEST_ROSETTA_WASM to the rosetta component")

BOX = b"""#usda 1.0
(
    defaultPrim = "Box"
    metersPerUnit = 1
    upAxis = "Z"
)

def Mesh "Box"
{
    uniform token subdivisionScheme = "none"
    int[] faceVertexCounts = [4, 4, 4, 4, 4, 4]
    int[] faceVertexIndices = [0, 1, 3, 2, 4, 6, 7, 5, 0, 4, 5, 1, 2, 3, 7, 6, 0, 2, 6, 4, 1, 5, 7, 3]
    point3f[] points = [(0, 0, 0), (2, 0, 0), (0, 1, 0), (2, 1, 0), (0, 0, 3), (2, 0, 3), (0, 1, 3), (2, 1, 3)]
}
"""


def scene(*refs: str) -> bytes:
    parts = "\n".join(f'    def "P{i}" (prepend references = @{r}@) {{}}' for i, r in enumerate(refs))
    return f'#usda 1.0\n(\n    defaultPrim = "World"\n    metersPerUnit = 1\n    upAxis = "Z"\n)\n\ndef Xform "World"\n{{\n{parts}\n}}\n'.encode()


@pytest.fixture
def folder(conn):
    """A folder under the drive root; ``folder(name, parent=None, restricted=False)``."""

    def make(name: str, parent=None, restricted: bool = False):
        if parent is None:
            row = conn.execute("SELECT id FROM nodes WHERE parent_id IS NULL").fetchone()
            if row is None:
                parent = uuid7()
                conn.execute("INSERT INTO nodes (id, parent_id, kind, name) VALUES (%s, NULL, 'folder', '')", (parent,))
            else:
                parent = row[0]
        fid = uuid7()
        conn.execute(
            "INSERT INTO nodes (id, parent_id, kind, name, restricted) VALUES (%s, %s, 'folder', %s, %s)",
            (fid, parent, name, restricted),
        )
        return fid

    return make


def put(conn, make_file, folder_id, name: str, data: bytes):
    f = make_file(name, data, "application/octet-stream")
    conn.execute("UPDATE nodes SET parent_id = %s WHERE id = %s", (folder_id, f.node_id))
    return f


def with_rosetta(ctx):
    return dataclasses.replace(ctx, settings=dataclasses.replace(ctx.settings, rosetta_wasm=ROSETTA))


def extract(conn, ctx, f):
    jid = add_job(conn, "extract", {"version_id": str(f.version_id)})
    run_next(conn, ctx, ("extract",))
    assert job_row(conn, jid)["status"] == "done"


def derivatives(conn, version_id):
    return {k: (key, size) for k, key, size in conn.execute("SELECT kind, object_key, size FROM derivatives WHERE version_id = %s", (version_id,))}


def metadata_of(storage, d):
    import json

    key, size = d["metadata"]
    return json.loads(storage.get_bytes(key, size))


# --- unit -----------------------------------------------------------------------


@pytest.mark.parametrize(
    "resolved, rel",
    [
        ("/in/assets/Ball/Ball.usd", "assets/Ball/Ball.usd"),
        ("/in/46%20Mountain%20St/Review.usd", "46 Mountain St/Review.usd"),
        ("/in/assets/../parts/a.usd", "parts/a.usd"),
        ("/in/../outside.usd", None),
        ("/in/", None),
        ("https://assets.example.com/Library/a.usd", None),
        ("/in/@urls/https/assets.example.com/Library/a.usd", None),
        ("/etc/passwd", None),
        (None, None),
        ("", None),
    ],
)
def test_relative_paths_stay_inside_the_folder(resolved, rel):
    assert gather.relative(resolved) == rel


def test_only_layer_formats_gather():
    assert gather.wants("Kitchen_set.usd") and gather.wants("a.USDA") and gather.wants("geom.usdc")
    assert not gather.wants("scene.usdz")  # a package holds its own layers
    assert not gather.wants("panel.glb") and not gather.wants("notes.txt")


def test_note_after_gathering_says_what_is_missing():
    err = {"code": "source.incomplete", "backendCode": "usd.incomplete", "detail": {"missing": [{}, {}, {}]}}
    assert model._note(err) == "this USD scene is assembled from 3 other files it references; those scenes can’t be previewed yet"
    assert model._note(err, gathered=True) == "3 files this USD scene references aren’t in its folder in the drive"


# --- with rosetta ---------------------------------------------------------------


@needs_rosetta
def test_a_scene_assembled_from_its_folder_gets_a_thumbnail_and_glb(conn, ctx, make_file, storage, folder):
    top = folder("Kitchen")
    parts = folder("parts", top)
    put(conn, make_file, parts, "box.usda", BOX)
    root = put(conn, make_file, top, "set.usda", scene("./parts/box.usda"))
    extract(conn, with_rosetta(ctx), root)
    d = derivatives(conn, root.version_id)
    assert {"thumbnail", "model", "metadata"} <= set(d)
    meta = metadata_of(storage, d)
    assert meta["triangles"] == 12 and meta["viewer"] == "ready" and meta["gathered_files"] == 1
    assert "partial" not in meta


@needs_rosetta
def test_files_outside_the_folder_or_restricted_are_not_gathered(conn, ctx, make_file, settings, folder, tmp_path):
    put(conn, make_file, folder("Elsewhere"), "outside.usda", BOX)
    top = folder("Kitchen")
    locked = folder("locked", top, restricted=True)
    put(conn, make_file, locked, "secret.usda", BOX)
    parts = folder("parts", top)
    put(conn, make_file, parts, "box.usda", BOX)
    root = put(conn, make_file, top, "set.usda", scene("./parts/box.usda", "../Elsewhere/outside.usda", "./locked/secret.usda", "./parts/nope.usda"))
    src = tmp_path / "set.usda"
    src.write_bytes(root.data)
    s = dataclasses.replace(settings, rosetta_wasm=ROSETTA, tmp_dir=str(tmp_path))
    row = {"node_id": root.node_id, "name": "set.usda"}
    with gather.staged(conn, ctx.storage, row, str(src), s) as st:
        assert st is not None and st.files == 1
        staged = sorted(os.path.relpath(os.path.join(dp, f), os.path.dirname(st.path)) for dp, _, fs in os.walk(os.path.dirname(st.path)) for f in fs)
        assert staged == ["parts/box.usda", "set.usda"]
    assert not os.path.exists(os.path.dirname(st.path))  # cleaned up


@needs_rosetta
def test_a_scene_with_no_references_is_left_alone(conn, ctx, make_file, settings, tmp_path):
    f = make_file("box.usda", BOX, "application/octet-stream")
    src = tmp_path / "box.usda"
    src.write_bytes(BOX)
    s = dataclasses.replace(settings, rosetta_wasm=ROSETTA, tmp_dir=str(tmp_path))
    with gather.staged(conn, ctx.storage, {"node_id": f.node_id, "name": "box.usda"}, str(src), s) as st:
        assert st is not None and st.files == 0


KITCHEN_SET = os.environ.get("DRIVE_TEST_KITCHEN_SET", "")


@needs_rosetta
@pytest.mark.skipif(not os.path.exists(os.path.join(KITCHEN_SET or "/nonexistent", "Kitchen_set.usd")), reason="set DRIVE_TEST_KITCHEN_SET to Pixar's Kitchen_set folder")
@pytest.mark.parametrize("root_name", ["Kitchen_set.usd", "Kitchen_set_instanced.usd"])
def test_kitchen_set(conn, ctx, make_file, storage, folder, root_name):
    """The acceptance case: Pixar's Kitchen_set uploaded as a folder (root,
    assets/<Name>/<Name>.usd, payloads, geometry) gets a thumbnail and a GLB."""
    top = folder("Kitchen_set")
    ids = {"": top}
    root = None
    for dirpath, dirs, files in os.walk(KITCHEN_SET):
        rel = os.path.relpath(dirpath, KITCHEN_SET).replace(os.sep, "/")
        rel = "" if rel == "." else rel
        for d in sorted(dirs):
            ids[f"{rel}/{d}".lstrip("/")] = folder(d, ids[rel])
        for name in files:
            with open(os.path.join(dirpath, name), "rb") as fh:
                f = put(conn, make_file, ids[rel], name, fh.read())
            if rel == "" and name == root_name:
                root = f
    assert root is not None
    extract(conn, with_rosetta(ctx), root)
    d = derivatives(conn, root.version_id)
    assert {"thumbnail", "model"} <= set(d), metadata_of(storage, d)
    meta = metadata_of(storage, d)
    # Its polygons need repair and some primvars are dropped, so it reads as partial: that is honest.
    assert meta["gathered_files"] == 228 and meta["viewer"] == "ready" and meta["triangles"] > 0
