# Toy example a: todo list and counter

Two databases in one folder: `todo.sqlite` and `counter.sqlite`, each created
from schema SQL with its named statements. The script writes and reads them,
retries an operation, runs 16 writers at once (8 per file, unpinned), shows a
pinned writer losing a race with `409 version_conflict`, reads "changes since a
cursor", and receives the signed `database.committed` webhooks in a tiny
receiver of its own (`../drive.py`, standard library only).

## Run it

Against a local dev drive with `DRIVE_DATABASES=1` (it signs in through the dev
login, so never point it at a real drive). Ports come from gerry:

```sh
python3 todo.py                      # API at 127.0.0.1:$(gerry port --owner drive-databases/api -q)
python3 todo.py --drive http://127.0.0.1:<port> --email carl@example.com
```

The webhook receiver listens on `gerry port --owner drive-databases/hook -q`
(the local drive allows http and loopback webhook URLs; a deployed one does not).

## Output (captured 2026-11-22, local stack, round 2)

```
signed in as Carl (member); folder 01a20270-0ab1-7776-b48f-68943c9a8b32; webhook -> http://127.0.0.1:51151/hook
created todo.sqlite seq 1 tables ['todo'] statements ['add', 'finish']
created counter.sqlite seq 1
add milk+eggs -> version ec0c2acf seq 2 ids [1, 2]
retry same operation_id -> replayed=True same version=True
query -> ['id', 'title', 'done'] [[1, 'milk', 1], [2, 'eggs', 0]]
write through /query refused: 422 sql_error: queries are read-only: start with SELECT, WITH, VALUES, EXPLAIN or PRAGMA
16 parallel writers (8 per file) in 1.77s: counter hits=8 (want 8), parallel todos=8 (want 8), attempts per write [1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1]
pinned loser: 409 version_conflict
todo changes after seq 1: [(2, 'todo/add-milk', ['add', 'add']), (3, 'todo/finish-1', ['finish']), (4, 'todo/par-5', ['add']), (5, 'todo/par-0', ['add'])]... next_cursor 11
changes after 11: 0 (head_committed=True)
webhooks received 21/21, signatures verified; seqs per database: counter.sqlite: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10]; todo.sqlite: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11]
sample payload: {name: counter.sqlite, seq: 10, operation_id: bump/race/winner, statements: ['bump'], attempts: 1}
```

What to read in it:

- The retry with the same `operation_id` returns the original version
  (`replayed=True`) and runs nothing twice.
- 16 writers, two files: nothing is lost (`hits=8`, 8 parallel todos). All
  16 come from one caller (this script's token), and one caller holds at most
  half of an API process's write slots (1 of 2 by default), so its writes ran
  one after another in the drive's bounded queue: every one on the newest
  version, `attempts` 1 each, 1.77 s in all. Writes from different callers
  run side by side and serialise by compare-and-swap instead (`attempts` above
  1 are unpinned writers the drive re-ran on a newer version; see
  `../manifest`, where the farm and the designer race).
- The pinned writer that lost gets `409 version_conflict` and decides itself.
- Every commit is one webhook with a gapless per-database `seq`, matching
  `GET …/database/changes`.
