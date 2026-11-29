#!/usr/bin/env python3
"""Toy example a: a todo list and a counter, as two databases in the drive.

Creates both from schema SQL with named statements, writes and reads them,
runs parallel writers across the two files and on one file, retries an
operation, shows a pinned writer losing a race, reads "changes since a
cursor", and receives the signed database.committed webhooks.

    python3 todo.py [--drive URL] [--email dev-person@pock.example]

Local dev drives only (it signs in through the dev login).
"""

import argparse
import os
import sys
import time
from concurrent.futures import ThreadPoolExecutor

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))
from drive import Drive, DriveError, WebhookReceiver, gerry_port  # noqa: E402

TODO_SCHEMA = """
CREATE TABLE todo (
  id INTEGER PRIMARY KEY,
  title TEXT NOT NULL,
  done INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0, 1))
) STRICT;
"""
TODO_STATEMENTS = [
    {"name": "add", "sql": "INSERT INTO todo (title) VALUES (:title) RETURNING id", "description": "Add a todo"},
    {"name": "finish", "sql": "UPDATE todo SET done = 1 WHERE id = :id", "description": "Mark a todo done"},
]
COUNTER_SCHEMA = "CREATE TABLE counter (name TEXT PRIMARY KEY, n INTEGER NOT NULL) STRICT;"
COUNTER_STATEMENTS = [
    {"name": "bump", "sql": "INSERT INTO counter (name, n) VALUES (:name, 1) ON CONFLICT (name) DO UPDATE SET n = n + 1 RETURNING n"},
]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--drive", default=None, help="the drive's base URL (default: the local API's gerry port)")
    ap.add_argument("--email", default="carl@pock.example", help="a dev fixture person")
    ap.add_argument("--hook-port", default=None, help="webhook receiver port (default: gerry, owner drive-databases/hook)")
    a = ap.parse_args()
    base = a.drive or f"http://127.0.0.1:{gerry_port('drive-databases/api')}"
    hook = WebhookReceiver(a.hook_port or gerry_port("drive-databases/hook"))

    d = Drive.dev_login(base, a.email, "databases example (todo)")
    folder = d.mkdir(d.root_id, f"Database examples {time.strftime('%Y%m%d-%H%M%S')}")
    hook.secret = d.webhook(folder, hook.url)["secret"]
    print(f"signed in as {d.user['name']}; folder {folder}; webhook -> {hook.url}")

    todo = d.create_database(folder, "todo.sqlite", TODO_SCHEMA, TODO_STATEMENTS)
    counter = d.create_database(folder, "counter.sqlite", COUNTER_SCHEMA, COUNTER_STATEMENTS)
    t, c = todo["node_id"], counter["node_id"]
    print(f"created todo.sqlite seq {todo['seq']} tables {[x['name'] for x in todo['tables']]} statements {[s['name'] for s in todo['statements']]}")
    print(f"created counter.sqlite seq {counter['seq']}")

    # Write and read.
    r = d.run(t, "todo/add-milk", [("add", {"title": "milk"}), ("add", {"title": "eggs"})])
    ids = [s["rows"][0][0] for s in r["statements"]]
    print(f"add milk+eggs -> version {r['version_id'][-8:]} seq {r['seq']} ids {ids}")
    again = d.run(t, "todo/add-milk", [("add", {"title": "milk"}), ("add", {"title": "eggs"})])
    print(f"retry same operation_id -> replayed={again['replayed']} same version={again['version_id'] == r['version_id']}")
    d.run(t, "todo/finish-1", [("finish", {"id": ids[0]})])
    q = d.query(t, "SELECT id, title, done FROM todo ORDER BY id")
    print(f"query -> {q['columns']} {q['rows']}")
    try:
        d.query(t, "DELETE FROM todo")
    except DriveError as e:
        print(f"write through /query refused: {e}")

    # Parallel writers: 8 on each file at once, all unpinned.
    def bump(i, db, name):
        return d.run(db, f"bump/{name}/{i}", [("bump", {"name": name})])

    start = time.time()
    with ThreadPoolExecutor(16) as ex:
        futs = [ex.submit(bump, i, c, "hits") for i in range(8)]
        futs += [ex.submit(lambda i=i: d.run(t, f"todo/par-{i}", [("add", {"title": f"parallel {i}"})])) for i in range(8)]
        res = [f.result() for f in futs]
    took = time.time() - start
    attempts = sorted(x["attempts"] for x in res)
    n = d.query(c, "SELECT n FROM counter WHERE name = 'hits'")["rows"][0][0]
    m = d.query(t, "SELECT count(*) FROM todo WHERE title LIKE 'parallel %'")["rows"][0][0]
    print(f"16 parallel writers (8 per file) in {took:.2f}s: counter hits={n} (want 8), parallel todos={m} (want 8), attempts per write {attempts}")

    # A pinned writer that lost the race gets 409 and decides itself.
    head = d.info(c)["version_id"]
    d.run(c, "bump/race/winner", [("bump", {"name": "race"})], base_version_id=head)
    try:
        d.run(c, "bump/race/loser", [("bump", {"name": "race"})], base_version_id=head)
    except DriveError as e:
        print(f"pinned loser: {e.status} {e.code}")

    # Changes since a cursor.
    ch = d.changes(t, after=1)
    print(f"todo changes after seq 1: {[(x['seq'], x['operation_id'], x['statements']) for x in ch['items'][:4]]}... next_cursor {ch['next_cursor']}")
    nothing = d.changes(t, after=ch["next_cursor"])
    print(f"changes after {ch['next_cursor']}: {len(nothing['items'])} (head_committed={nothing['head_committed']})")

    # The webhooks: one database.committed per commit, signed.
    want = ch["next_cursor"] + d.changes(c)["next_cursor"]
    evs = hook.wait(want, timeout=90)
    by_db = {}
    for ev in evs:
        data = ev["data"]
        by_db.setdefault(data["name"], []).append(data["seq"])
    print(f"webhooks received {len(evs)}/{want}, signatures verified; seqs per database: " + "; ".join(f"{k}: {sorted(v)}" for k, v in sorted(by_db.items())))
    if evs:
        sample = evs[-1]["data"]
        print(f"sample payload: {{name: {sample['name']}, seq: {sample['seq']}, operation_id: {sample['operation_id']}, statements: {sample['statements']}, attempts: {sample['attempts']}}}")
    hook.close()


if __name__ == "__main__":
    main()
