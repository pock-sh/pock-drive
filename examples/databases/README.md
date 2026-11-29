# Database examples

Small programs against the drive's database API (`docs/databases.md`), Python
standard library only, for a local dev drive with `DRIVE_DATABASES=1`.

- [`todo/`](todo/): create, register, query and write; parallel writers on two
  files and on one; retries; a webhook receiver; changes since a cursor.
- [`manifest/`](manifest/): a mini project manifest from the project-manifest
  schema (read from that repo at run time): designer edits, render inserts with
  a dedupe key, a revision and change row per write.

`drive.py` is the shared client: dev sign-in, a personal API token, the
database calls, and a signature-checking webhook receiver.
