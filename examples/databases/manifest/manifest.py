#!/usr/bin/env python3
"""Toy example b: a mini project manifest as a drive database.

Creates project.sqlite from the project-manifest repo's real schema (read
from the path you pass, at run time; nothing of it is copied here), seeds a
project that validates, then plays the case the manifest needs: a designer
edits a floor while a render integration lands media. Every change goes
through a registered operation that bumps manifest.revision and appends a
project_change row in the same commit; the domain statements are internal,
so nobody can run one without the rest. At the end the file is downloaded
and round-tripped through the manifest repo's own tool (export-json, which
validates against the JSON schema, then import-json and export-json again).

    python3 manifest.py /path/to/project-manifest [--drive URL] [--email ...]

Local dev drives only (it signs in through the dev login).
"""

import argparse
import json
import os
import subprocess
import sys
import tempfile
import threading
import time

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))
from drive import Drive, DriveError, WebhookReceiver, gerry_port  # noqa: E402

# Positions are MAX(position)+1 per owner, so a deletion never makes two rows
# want the same slot (COUNT(*) would).
NEXT = "(SELECT coalesce(max(position), -1) + 1 FROM {t} WHERE owner_row = 1)"

# Every statement is internal: it runs only as a step of an operation below.
STATEMENTS = [
    {"name": "seed_manifest", "sql": "INSERT INTO manifest (row_id, schema_version, revision, updated_at, include_floors, include_spaces, include_deliverables, include_media_versions) "
     "VALUES (1, '1.0.0', 1, :at, 1, 1, 1, 1)"},
    {"name": "insert_project", "sql": "INSERT INTO project (owner_row, id, name, address_line1, address_locality, address_region, address_postcode, address_country_code, "
     "location_building_pin_crs, location_building_pin_latitude, location_building_pin_longitude, location_building_pin_source) "
     "VALUES (1, :project_id, :project_name, :line1, :locality, :region, :postcode, :country, 'WGS84', :lat, :lon, :pin_source)"},
    {"name": "seed_sources", "sql": "INSERT INTO sources (owner_row, include_twins) VALUES (1, 1)"},
    # A twin's root is a directory (the schema wants a trailing slash).
    {"name": "seed_twin", "sql": "INSERT INTO twin (owner_row, position, id, root_uri, design_revision) SELECT row_id, 0, :twin_id, :root_uri, :design_revision FROM sources"},
    {"name": "add_still", "sql": "INSERT INTO deliverable (owner_row, position, id, kind, purpose, state, name, twin_id, design_revision) "
     f"VALUES (1, {NEXT.format(t='deliverable')}, :deliverable_id, 'still', 'look', 'pendingCamera', :deliverable_name, :twin_id, :design_revision)"},
    # A still deliverable has its still-camera object.
    {"name": "add_still_camera", "sql": "INSERT INTO still_camera (owner_row, sequence_camera_prim, frame, output_name) "
     "SELECT row_id, :camera_prim, :frame, :output_name FROM deliverable WHERE id = :deliverable_id"},
    {"name": "upsert_floor", "sql": f"INSERT INTO floor (owner_row, position, id, name, floor_number) VALUES (1, {NEXT.format(t='floor')}, :floor_id, :floor_name, :floor_number) "
     "ON CONFLICT (id) DO UPDATE SET name = excluded.name, floor_number = excluded.floor_number"},
    {"name": "upsert_space", "sql": f"INSERT INTO space (owner_row, position, id, name, net_floor_area_sqm) VALUES (1, {NEXT.format(t='space')}, :space_id, :space_name, :area) "
     "ON CONFLICT (id) DO UPDATE SET name = excluded.name, net_floor_area_sqm = excluded.net_floor_area_sqm"},
    # A space has at least one member (its floor).
    {"name": "set_space_member", "sql": "INSERT INTO space_member (owner_row, position, floor_id, whole_floor, area_sqm) "
     "SELECT row_id, 0, :member_floor_id, 0, :area FROM space WHERE id = :space_id "
     "ON CONFLICT (owner_row, position) DO UPDATE SET floor_id = excluded.floor_id, whole_floor = excluded.whole_floor, area_sqm = excluded.area_sqm"},
    # The producer key dedupes re-deliveries, but only identical ones: a
    # duplicate key with a different deliverable, design revision, id or
    # artifact sets position -1, which the schema's CHECK refuses, so the
    # whole transaction fails instead of the conflicting output being
    # dropped. An identical one changes nothing (and so bumps nothing).
    {"name": "insert_media_version", "sql": "INSERT INTO media_version (owner_row, position, id, deliverable_id, design_revision, created_at, role, producer_environment, "
     "producer_system, producer_job_id, producer_output_id, artifact_storage, artifact_uri) "
     f"VALUES (1, {NEXT.format(t='media_version')}, :media_id, :deliverable_id, :design_revision, :created_at, :role, :env, :system, :job, :output, 'https', :uri) "
     "ON CONFLICT (producer_environment, producer_system, producer_job_id, producer_output_id, role) DO UPDATE SET position = -1 "
     "WHERE NOT (media_version.id IS excluded.id AND media_version.deliverable_id IS excluded.deliverable_id "
     "AND media_version.design_revision IS excluded.design_revision AND media_version.artifact_uri IS excluded.artifact_uri) RETURNING id"},
    # changes() is the row count of the step before, so these follow the
    # operation's last domain step. Upserts always count 1 (also when the
    # values are the same), so only a deduplicated media insert can be 0.
    {"name": "bump_revision", "sql": "UPDATE manifest SET revision = revision + 1, updated_at = :at WHERE row_id = 1 AND changes() > 0"},
    # The log rows are fixed per operation: a caller can't log a change it
    # didn't make. Collections are the drive_records view's.
    {"name": "log_project", "sql": "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) "
     "SELECT revision, 'project.created', 'projects', :project_id, :at FROM manifest WHERE row_id = 1 AND changes() > 0"},
    {"name": "log_floor", "sql": "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) "
     "SELECT revision, 'floor.updated', 'floors', :floor_id, :at FROM manifest WHERE row_id = 1 AND changes() > 0"},
    {"name": "log_floors", "sql": "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) "
     "SELECT revision, 'floors.updated', 'floors', '*', :at FROM manifest WHERE row_id = 1 AND changes() > 0"},
    {"name": "log_space", "sql": "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) "
     "SELECT revision, 'space.updated', 'spaces', :space_id, :at FROM manifest WHERE row_id = 1 AND changes() > 0"},
    {"name": "log_media", "sql": "INSERT INTO project_change (revision, event_type, collection, record_key, occurred_at) "
     "SELECT revision, 'media.created', 'media', :media_id, :at FROM manifest WHERE row_id = 1 AND changes() > 0"},
]
for st in STATEMENTS:
    st["internal"] = True


def op(name, params, steps, **kw):
    return {"name": name, "params": params, "steps": [{"statement": s} if isinstance(s, str) else s for s in steps], **kw}


SEED = ["at", "project_id", "project_name", "line1", "locality", "region", "postcode", "country", "lat", "lon", "pin_source",
        "twin_id", "root_uri", "design_revision", "deliverable_id", "deliverable_name", "camera_prim", "frame", "output_name",
        "floors", "space_id", "space_name", "area", "member_floor_id"]
OPERATIONS = [
    op("seed_project", SEED, ["seed_manifest", "insert_project", "seed_sources", "seed_twin", "add_still", "add_still_camera",
                              {"statement": "upsert_floor", "each": "floors"}, "upsert_space", "set_space_member", "log_project"],
       min_role="manager", description="Create the project (managers)"),
    op("set_floor", ["floor_id", "floor_name", "floor_number", "at"], ["upsert_floor", "bump_revision", "log_floor"], description="Designer: add or edit a floor"),
    op("set_floors", ["floors", "at"], [{"statement": "upsert_floor", "each": "floors"}, "bump_revision", "log_floors"], description="Realign many floors in one change"),
    op("set_space", ["space_id", "space_name", "area", "member_floor_id", "at"], ["upsert_space", "set_space_member", "bump_revision", "log_space"],
       description="Designer: add or edit a space and its floor"),
    op("record_render", ["media_id", "deliverable_id", "design_revision", "created_at", "role", "env", "system", "job", "output", "uri", "at"],
       ["insert_media_version", "bump_revision", "log_media"], description="Render: a finished output"),
]


def now():
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())


def call(name, **params):
    return {"operation": name, "params": params}


class Outbox:
    """The render integration persists each request before sending it, and
    retries the stored request byte for byte (rebuilding it with a new
    timestamp would change its hash and be refused as a different change)."""

    def __init__(self, path):
        self.path = path
        self.items = {}

    def request(self, job, output, role="still"):
        key = f"local/farm/{job}/{output}/{role}"
        if key not in self.items:
            t = now()
            # The role is part of the media id: a poster and a playable video
            # from one output are two media versions.
            self.items[key] = {"operation_id": f"render:{key}", "calls": [call(
                "record_render", media_id=f"mv-{job}-{output}-{role}", deliverable_id="still-lobby", design_revision="r1", created_at=t, role=role,
                env="local", system="farm", job=job, output=output, uri=f"https://renders.example/{job}/{output}/{role}.png", at=t)]}
            with open(self.path, "w", encoding="utf-8") as f:
                json.dump(self.items, f)
        return self.items[key]

    def send(self, d, db, job, output, role="still"):
        r = self.request(job, output, role)
        return d.run(db, r["operation_id"], r["calls"])


def tool(repo, *args):
    p = subprocess.run([sys.executable, os.path.join(repo, "tools", "manifest.py"), *args], capture_output=True, text=True)
    if p.returncode:
        raise SystemExit(f"manifest.py {args[0]} failed: {p.stdout}{p.stderr}")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("manifest_repo", help="path to the project-manifest repository (its schema and tool are used from there)")
    ap.add_argument("--drive", default=None)
    ap.add_argument("--email", default="carl@pock.example")
    ap.add_argument("--hook-port", default=None)
    a = ap.parse_args()
    with open(os.path.join(a.manifest_repo, "schema-versions", "1.0.0", "project.sql"), encoding="utf-8") as f:
        schema = f.read()
    base = a.drive or f"http://127.0.0.1:{gerry_port('drive-databases/api')}"
    hook = WebhookReceiver(a.hook_port or gerry_port("drive-databases/hook"))
    work = tempfile.TemporaryDirectory()
    outbox = Outbox(os.path.join(work.name, "outbox.json"))

    d = Drive.dev_login(base, a.email, "databases example (manifest)")
    folder = d.mkdir(d.root_id, f"Manifest example {time.strftime('%Y%m%d-%H%M%S')}")
    hook.secret = d.webhook(folder, hook.url, ("database.committed", "database.replaced"))["secret"]

    # The schema file as it is: PRAGMA foreign_keys = ON; BEGIN; ... COMMIT;
    info = d.create_database(folder, "project.sqlite", schema)
    db = info["node_id"]
    reg = d.set_statements(db, STATEMENTS, OPERATIONS)
    print(f"created project.sqlite from the 1.0.0 schema: application_id {info['application_id']:#x}, user_version {info['user_version']}, "
          f"{sum(t['type'] == 'table' for t in info['tables'])} tables, {sum(t['type'] == 'view' for t in info['tables'])} view(s); "
          f"registered {len(reg['items'])} internal statements and {len(reg['operations'])} operations")

    seed = d.run(db, "seed", [call(
        "seed_project", at=now(), project_id="demo", project_name="Demo Tower", line1="1 Example Street", locality="Sydney", region="NSW", postcode="2000",
        country="AU", lat=-33.8688, lon=151.2093, pin_source="example", twin_id="twin-main", root_uri="https://twins.example/Projects/demo/",
        design_revision="r1", deliverable_id="still-lobby", deliverable_name="Lobby still", camera_prim="/World/Cameras/Lobby", frame=1, output_name="lobby",
        floors=[{"floor_id": "L1", "floor_name": "Ground", "floor_number": 1}, {"floor_id": "L2", "floor_name": "Level 2", "floor_number": 2}],
        space_id="S-201", space_name="Suite 201", area=120.5, member_floor_id="L2")])
    print(f"seeded (one operation, {seed['statements'][0]['changes']} rows) -> seq {seed['seq']}")

    # The invariant: a domain statement on its own is refused.
    try:
        d.run(db, "direct:L2", [("upsert_floor", {"floor_id": "L2", "floor_name": "sneaky", "floor_number": 2})])
        raise SystemExit("a direct upsert_floor was accepted")
    except DriveError as e:
        print(f"upsert_floor called directly -> {e.status} {e.code}: {e.body.get('message')}")

    # The designer opens the editor: it shows version V (the head now).
    shown = d.info(db)["version_id"]
    rev = d.query(db, "SELECT revision FROM manifest")["rows"][0][0]
    print(f"designer opens version {shown[-8:]} (manifest.revision {rev}) and starts renaming L2")

    # Meanwhile a render lands (unpinned: it doesn't care what the designer sees).
    r = outbox.send(d, db, "job-7", "out-1")
    print(f"render job-7/out-1 lands -> seq {r['seq']}, media_version {r['statements'][0]['steps'][0]['rows'][0][0]}")

    # The designer saves against the version on screen: the drive refuses.
    save = [call("set_floor", floor_id="L2", floor_name="Level 2 (Lobby)", floor_number=2, at=now())]
    try:
        d.run(db, "designer:rename-L2", save, base_version_id=shown)
    except DriveError as e:
        print(f"designer save on {shown[-8:]} -> {e.status} {e.code}: reload, re-check, save again")
    head = d.info(db)["version_id"]
    s = d.run(db, "designer:rename-L2", save, base_version_id=head)
    print(f"designer saves on {head[-8:]} -> seq {s['seq']}")

    # Re-deliveries: the stored request again (replayed), the same output under
    # a new operation id from another process (deduplicated: no row, no
    # revision), and a conflicting output under the same producer key (refused).
    again = outbox.send(d, db, "job-7", "out-1")
    print(f"render re-delivered from the outbox, same operation id -> replayed={again['replayed']} seq {again['seq']}")
    dup = d.run(db, "render:another-process", outbox.request("job-7", "out-1")["calls"])
    print(f"render re-sent, new operation id -> {dup['statements'][0]['changes']} rows changed, revision not bumped")
    bad = json.loads(json.dumps(outbox.request("job-7", "out-1")["calls"]))
    bad[0]["params"]["uri"] = "https://renders.example/job-7/out-1/other.png"
    try:
        d.run(db, "render:conflicting", bad)
        raise SystemExit("a conflicting re-delivery was accepted")
    except DriveError as e:
        print(f"conflicting output under the same producer key -> {e.status} {e.code} (nothing committed)")
    poster = outbox.send(d, db, "job-7", "out-1", role="poster")
    print(f"a poster from the same output -> {poster['statements'][0]['steps'][0]['rows'][0][0]} (seq {poster['seq']})")

    # A compound edit whose last domain step changes nothing new still bumps.
    before = d.query(db, "SELECT revision FROM manifest")["rows"][0][0]
    d.run(db, "designer:S-201-area", [call("set_space", space_id="S-201", space_name="Suite 201", area=125.0, member_floor_id="L2", at=now())])
    after = d.query(db, "SELECT revision FROM manifest")["rows"][0][0]
    print(f"compound edit (area changed, member the same) -> revision {before} -> {after}")

    # Renders and designer edits at the same time: renders unpinned, the designer retrying on conflict.
    errors = []

    def farm():
        for i in range(2, 6):
            try:
                outbox.send(d, db, "job-8", f"out-{i}")
            except DriveError as e:
                errors.append(e)

    def designer():
        for i in range(3):
            for _ in range(10):
                base = d.info(db)["version_id"]
                try:
                    d.run(db, f"designer:area-{i}", [call("set_space", space_id="S-201", space_name="Suite 201", area=121.0 + i, member_floor_id="L2", at=now())],
                          base_version_id=base)
                    break
                except DriveError as e:
                    if e.code != "version_conflict":
                        raise

    ts = [threading.Thread(target=farm), threading.Thread(target=designer)]
    [t.start() for t in ts]
    [t.join() for t in ts]
    print(f"4 renders and 3 designer saves at once: {len(errors)} errors")

    # A bulk realignment: 96 floors in one set-based operation, one commit.
    floors = [{"floor_id": f"F{i:02d}", "floor_name": f"Floor {i}", "floor_number": i} for i in range(3, 99)]
    bulk = d.run(db, "designer:realign", [call("set_floors", floors=floors, at=now())])
    print(f"set_floors with {len(floors)} floors -> one commit, seq {bulk['seq']}, {bulk['statements'][0]['changes']} rows")

    q = d.query(db, "SELECT revision FROM manifest")["rows"][0][0]
    pc = d.query(db, "SELECT revision, event_type, collection, record_key FROM project_change ORDER BY revision")["rows"]
    mv = d.query(db, "SELECT count(*) FROM media_version")["rows"][0][0]
    nf = d.query(db, "SELECT count(*) FROM floor")["rows"][0][0]
    print(f"manifest.revision {q}; project_change revisions 1..{pc[-1][0]} (contiguous: {[r[0] for r in pc] == list(range(1, q + 1))})")
    print(f"media versions {mv} (want 6: 5 stills and a poster); floors {nf}")
    print("project_change: " + "; ".join(f"{r[0]} {r[1]} {r[2]}/{r[3]}" for r in pc))

    # Round trip through the manifest repo's own tool: the file the drive
    # holds exports to JSON that validates, and imports back to the same JSON.
    path = os.path.join(work.name, "project.sqlite")
    with open(path, "wb") as f:
        f.write(d.download(db))
    tool(a.manifest_repo, "export-json", path, os.path.join(work.name, "a.json"))
    tool(a.manifest_repo, "import-json", os.path.join(work.name, "a.json"), os.path.join(work.name, "b.sqlite"))
    tool(a.manifest_repo, "export-json", os.path.join(work.name, "b.sqlite"), os.path.join(work.name, "b.json"))
    with open(os.path.join(work.name, "a.json"), encoding="utf-8") as f:
        doc = json.load(f)
    with open(os.path.join(work.name, "b.json"), encoding="utf-8") as f:
        same = json.load(f) == doc
    print(f"round trip (manifest.py export-json, import-json, export-json): valid, identical={same}; project {doc['project']['id']}, "
          f"{len(doc['floors'])} floors, {len(doc['spaces'])} space(s) with {len(doc['spaces'][0]['members'])} member(s), "
          f"twin root {doc['sources']['twins'][0]['rootUri']}, {len(doc['mediaVersions'])} media versions")

    ch = d.changes(db)
    evs = hook.wait(ch["next_cursor"], timeout=90)
    print(f"database.committed webhooks: {len(evs)}/{ch['next_cursor']} received, signed; "
          f"seqs {sorted(e['data']['seq'] for e in evs)}")
    for e in sorted(evs, key=lambda e: e["data"]["seq"])[:4]:
        x = e["data"]
        print(f"  seq {x['seq']} {x['operation_id']} operations {x['operations']}")
    hook.close()
    work.cleanup()


if __name__ == "__main__":
    main()
