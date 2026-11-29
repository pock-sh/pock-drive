# Project scripts (vendored)

A copy of the scripts of the project format, `pock-projects/scripts`, at commit
`e95f8650508de35de36872af47e6cfcb8a520537` (also in `release.json`). That repository is
the source of truth: change them there, not here. Its `scripts/README.md` explains what
each script does.

Refresh this copy from a clean checkout of `pock-projects`:

```sh
tools/opj bundle --dir <drive>/examples/project-scripts
```

and update the commit above. Plain files only, no symlinks.

`api/internal/e2e/scripts_project_examples_test.go` uploads, approves, binds and runs
them with fictional data (the Avengers Tower project). `create_project.lua` names its
group, "Project creators", by name; the test makes that group.

## Found while writing these

Fixed in the drive since (scripts v2, fix 1):

- A link passed to `run.reveal` was accepted but never shown. A link the run made is now
  revealed to the person who ran it, with its address, when they could have made that
  link themselves (`TestScriptsRevealLink`); `request_files` (managers of the project, `at = "folder"`, no write-beyond)
  is that shape.
- `db.run` gave a script an editor's standing, so a manager-only operation
  (`seed_project`) was refused, and `create_project` asked for `links.create [view]` to
  get a manager's standing. The identity now runs the operations its approved `db.run`
  names (`TestScriptsDBOperationsForTheIdentity`); the workaround is gone.

Changed for the external review (2026-11), in this copy and on the local branch
`scripts/review3` of `pock-projects` (not yet merged there; `release.json` still names
`e95f865`):

- `request_files` and `handover` return the link's id, not its address: the address
  reaches the person who ran the action through `run.reveal` alone (finding A).
- `tidy` trashes a request folder with `drive.nodes.trash(id, { if_empty = true })`: the
  drive counts everything in it, including what the run can't see, in the trash's own
  transaction (finding E).
- `inbox_tagger` notes its decision in the store before tagging and removes the note after
  announcing, so a retried delivery announces a file it tagged; `classified_log` keeps its
  counts and the files counted in one store value, so a retry counts a file once
  (finding F).
- `create_project` remembers each request and its steps in the store, and a second run
  with the same name resumes in the folder the record names, never in one it did not make
  (finding H).
