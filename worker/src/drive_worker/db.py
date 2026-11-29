"""Database connectivity supporting SQLite (default) and PostgreSQL.

When ``DRIVE_DB=postgres`` (or ``DRIVE_DATABASE_URL`` starts with ``postgres://`` /
``postgresql://``), returns a native ``psycopg.Connection``.

When ``DRIVE_DB=sqlite`` (default), returns a thin ``SQLiteConnection`` wrapper
around Python's stdlib ``sqlite3`` that implements the ``psycopg`` subset used by
the worker (``execute``, ``cursor(row_factory=dict_row)``, ``transaction()``,
``notifies()``, ``Jsonb``, ``%s`` / ``%(name)s`` placeholders, and Postgres SQL
dialect translation).
"""
from __future__ import annotations

import json
import os
import re
import sqlite3
import time
import uuid
from contextlib import contextmanager
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Iterator

import psycopg
from psycopg.rows import dict_row
from psycopg.types.json import Jsonb

from .config import Settings

DB_ERRORS = (psycopg.Error, sqlite3.Error)
OPERATIONAL_ERRORS = (psycopg.OperationalError, sqlite3.OperationalError)

_RE_CAST = re.compile(
    r"::(?:character\s+varying|double\s+precision|timestamp\s+with(?:out)?\s+time\s+zone|"
    r"time\s+with(?:out)?\s+time\s+zone|[a-zA-Z_][a-zA-Z0-9_]*)(?:\[\])*"
)
_RE_FOR_UPDATE = re.compile(
    r"\bFOR\s+(?:NO\s+KEY\s+)?(?:UPDATE|SHARE)(?:\s+OF\s+[a-zA-Z0-9_.,\s]+?)?(?:\s+(?:NOWAIT|SKIP\s+LOCKED))?\b",
    re.IGNORECASE,
)
_RE_IS_NOT_DISTINCT = re.compile(r"\bIS\s+NOT\s+DISTINCT\s+FROM\b", re.IGNORECASE)
_RE_IS_DISTINCT = re.compile(r"\bIS\s+DISTINCT\s+FROM\b", re.IGNORECASE)
_RE_ANY_NAMED = re.compile(r"=\s*ANY\s*\(\s*(%\([a-zA-Z_][a-zA-Z0-9_]*\)s|\?|:[\w]+|%s)\s*\)", re.IGNORECASE)
_RE_NOT_ALL_NAMED = re.compile(r"<>\s*ALL\s*\(\s*(%\([a-zA-Z_][a-zA-Z0-9_]*\)s|\?|:[\w]+|%s)\s*\)", re.IGNORECASE)
_RE_NOW_INTERVAL = re.compile(
    r"\bnow\(\)\s*([+-])\s*(?:interval\s+'([^']+)'|(%s|%\([a-zA-Z_][a-zA-Z0-9_]*\)s)\s*\*\s*interval\s+'1\s+second')",
    re.IGNORECASE,
)
_RE_NOW_MAKE_INT = re.compile(
    r"\bnow\(\)\s*([+-])\s*make_interval\s*\(\s*(secs|mins|days)\s*=>\s*(%s|%\([a-zA-Z_][a-zA-Z0-9_]*\)s|[^)]+)\)",
    re.IGNORECASE,
)
_RE_NOW = re.compile(r"\bnow\(\)", re.IGNORECASE)
_RE_BOOL_LIT = re.compile(r"\b(true|false)\b", re.IGNORECASE)
_RE_NAMED_PARAM = re.compile(r"%\(([a-zA-Z_][a-zA-Z0-9_]*)\)s")
_RE_LISTEN = re.compile(r"^\s*LISTEN\s+", re.IGNORECASE)


def _now_iso() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ")


def _encode_val(v: Any) -> Any:
    if v is None:
        return None
    if isinstance(v, Jsonb):
        return json.dumps(v.obj)
    if isinstance(v, uuid.UUID):
        return str(v)
    if isinstance(v, datetime):
        if v.tzinfo is None:
            v = v.replace(tzinfo=timezone.utc)
        return v.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ")
    if isinstance(v, bool):
        return 1 if v else 0
    if isinstance(v, (list, tuple)):
        return json.dumps([_encode_json_item(x) for x in v])
    if isinstance(v, dict):
        return json.dumps(v)
    return v


def _encode_json_item(x: Any) -> Any:
    if isinstance(x, uuid.UUID):
        return str(x)
    if isinstance(x, datetime):
        return x.isoformat()
    return x


def _decode_val(col: str, val: Any) -> Any:
    if isinstance(val, str) and col in ("payload", "data", "locator", "plan", "outputs", "tags", "meta"):
        s = val.strip()
        if (s.startswith("{") and s.endswith("}")) or (s.startswith("[") and s.endswith("]")):
            try:
                return json.loads(s)
            except ValueError:
                return val
    return val


def translate_sql(sql: str, params: Any = None) -> tuple[str, Any]:
    """Translate psycopg/Postgres SQL and params into sqlite3 SQL and params."""
    # Split out single-quoted literals so we don't mangle string contents.
    parts: list[tuple[str, bool]] = []
    buf: list[str] = []
    in_str = False
    i = 0
    n = len(sql)
    while i < n:
        c = sql[i]
        if in_str:
            buf.append(c)
            if c == "'":
                if i + 1 < n and sql[i + 1] == "'":
                    buf.append(sql[i + 1])
                    i += 1
                else:
                    parts.append(("".join(buf), True))
                    buf = []
                    in_str = False
        else:
            if c == "-" and i + 1 < n and sql[i + 1] == "-":
                while i < n and sql[i] != "\n":
                    i += 1
                buf.append("\n")
                i += 1
                continue
            if c == "'":
                if buf:
                    parts.append(("".join(buf), False))
                    buf = []
                buf.append(c)
                in_str = True
            else:
                buf.append(c)
        i += 1
    if buf:
        parts.append(("".join(buf), in_str))

    # First handle interval expressions on full SQL (they contain quoted interval literals).
    def _repl_now_int(m: re.Match[str]) -> str:
        sign = m.group(1)
        lit = m.group(2)
        ph = m.group(3)
        if lit:
            return f"strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '{sign}{lit}')"
        return f"strftime('%Y-%m-%dT%H:%M:%fZ', 'now', printf('{sign}%f seconds', {ph}))"

    def _repl_now_make(m: re.Match[str]) -> str:
        sign = m.group(1)
        unit = m.group(2).lower()
        expr = m.group(3).strip()
        sql_unit = {"secs": "seconds", "mins": "minutes", "days": "days"}[unit]
        return f"strftime('%Y-%m-%dT%H:%M:%fZ', 'now', printf('{sign}%f {sql_unit}', {expr}))"

    # Reassemble after applying non-literal rewrites
    full_pre = _RE_NOW_MAKE_INT.sub(_repl_now_make, _RE_NOW_INTERVAL.sub(_repl_now_int, sql))
    if full_pre != sql:
        return translate_sql(full_pre, params)

    out: list[str] = []
    for text, is_lit in parts:
        if is_lit:
            # psycopg escapes literal % as %% in LIKE patterns
            out.append(text.replace("%%", "%"))
            continue
        t = text
        t = _RE_CAST.sub("", t)
        t = _RE_FOR_UPDATE.sub("", t)
        t = _RE_IS_NOT_DISTINCT.sub("IS", t)
        t = _RE_IS_DISTINCT.sub("IS NOT", t)
        t = _RE_ANY_NAMED.sub(r" IN (SELECT value FROM json_each(\1))", t)
        t = _RE_NOT_ALL_NAMED.sub(r" NOT IN (SELECT value FROM json_each(\1))", t)
        t = _RE_NOW.sub("strftime('%Y-%m-%dT%H:%M:%fZ', 'now')", t)
        t = _RE_BOOL_LIT.sub(lambda m: "1" if m.group(1).lower() == "true" else "0", t)
        out.append(t)

    q = "".join(out)

    # Convert psycopg parameter placeholders (%s or %(name)s) to sqlite3 (? or :name)
    if params is None:
        return q.replace("%%", "%"), ()
    if isinstance(params, dict):
        q = _RE_NAMED_PARAM.sub(r":\1", q)
        q = q.replace("%%", "%")
        enc = {k: _encode_val(v) for k, v in params.items()}
        return q, enc
    # Positional %s placeholders
    q = q.replace("%%", "\x00PCT\x00").replace("%s", "?").replace("\x00PCT\x00", "%")
    enc_seq = tuple(_encode_val(v) for v in params)
    return q, enc_seq


class SQLiteCursor:
    def __init__(self, conn: SQLiteConnection, raw: sqlite3.Cursor, as_dict: bool) -> None:
        self._conn = conn
        self._raw = raw
        self._as_dict = as_dict

    @property
    def rowcount(self) -> int:
        return self._raw.rowcount

    @property
    def description(self):
        return self._raw.description

    def execute(self, sql: str, params: Any = None) -> SQLiteCursor:
        if _RE_LISTEN.match(sql):
            return self
        q, p = translate_sql(sql, params)
        self._raw.execute(q, p)
        return self

    def _wrap_row(self, row: tuple[Any, ...] | None) -> Any:
        if row is None:
            return None
        cols = [d[0] for d in (self._raw.description or ())]
        if self._as_dict:
            return {c: _decode_val(c, v) for c, v in zip(cols, row)}
        return tuple(_decode_val(c, v) for c, v in zip(cols, row))

    def fetchone(self) -> Any:
        return self._wrap_row(self._raw.fetchone())

    def fetchall(self) -> list[Any]:
        return [self._wrap_row(r) for r in self._raw.fetchall()]

    def __iter__(self) -> Iterator[Any]:
        for r in self._raw:
            yield self._wrap_row(r)

    def close(self) -> None:
        self._raw.close()

    def __enter__(self) -> SQLiteCursor:
        return self

    def __exit__(self, *exc: Any) -> None:
        self.close()


class SQLiteConnection:
    is_sqlite = True

    def __init__(self, path: str) -> None:
        p = path
        if p.startswith("file:"):
            p = p[5:]
        if "?" in p:
            p = p.split("?", 1)[0]
        Path(p).parent.mkdir(parents=True, exist_ok=True)
        self._raw = sqlite3.connect(p, timeout=30.0, isolation_level=None, check_same_thread=False)
        self._closed = False
        self._raw.execute("PRAGMA journal_mode=WAL")
        self._raw.execute("PRAGMA synchronous=NORMAL")
        self._raw.execute("PRAGMA busy_timeout=5000")
        self._raw.execute("PRAGMA foreign_keys=ON")
        self._raw.create_function("now", 0, _now_iso)
        self._raw.create_function("pg_notify", 2, lambda ch, payload: None)
        self._raw.create_function("pg_advisory_xact_lock", 1, lambda key: None)
        self._raw.create_function("pg_advisory_xact_lock", 2, lambda k1, k2: None)
        self._raw.create_function("gen_random_uuid", 0, lambda: str(uuid.uuid4()))

    @property
    def closed(self) -> bool:
        return self._closed

    def cursor(self, row_factory: Any = None) -> SQLiteCursor:
        return SQLiteCursor(self, self._raw.cursor(), as_dict=(row_factory is dict_row))

    def execute(self, sql: str, params: Any = None) -> SQLiteCursor:
        cur = self.cursor()
        cur.execute(sql, params)
        return cur

    @contextmanager
    def transaction(self) -> Iterator[None]:
        if self._raw.in_transaction:
            # Nested savepoint
            sp = f"sp_{uuid.uuid4().hex[:8]}"
            self._raw.execute(f"SAVEPOINT {sp}")
            try:
                yield
                self._raw.execute(f"RELEASE SAVEPOINT {sp}")
            except BaseException:
                self._raw.execute(f"ROLLBACK TO SAVEPOINT {sp}")
                self._raw.execute(f"RELEASE SAVEPOINT {sp}")
                raise
            return
        self._raw.execute("BEGIN IMMEDIATE")
        try:
            yield
            self._raw.execute("COMMIT")
        except BaseException:
            if self._raw.in_transaction:
                self._raw.execute("ROLLBACK")
            raise

    def commit(self) -> None:
        if self._raw.in_transaction:
            self._raw.execute("COMMIT")

    def rollback(self) -> None:
        if self._raw.in_transaction:
            self._raw.execute("ROLLBACK")

    def notifies(self, timeout: float = 1.0, stop_after: int = 1) -> Iterator[Any]:
        time.sleep(min(max(timeout, 0.05), 0.5))
        return iter(())

    def close(self) -> None:
        if not self._closed:
            self._closed = True
            self._raw.close()

    def __enter__(self) -> SQLiteConnection:
        return self

    def __exit__(self, *exc: Any) -> None:
        self.close()


def sqlite_path_from_settings(settings: Settings) -> str:
    url = settings.database_url.strip()
    if url:
        return url
    return str(Path(settings.data_dir) / "pock-drive.db")


def connect(settings: Settings) -> Any:
    driver = (settings.db_driver or "").strip().lower()
    if driver == "postgres" or settings.database_url.startswith(("postgres://", "postgresql://")):
        return psycopg.connect(
            settings.database_url,
            autocommit=True,
            application_name="drive-worker",
            connect_timeout=10,
        )
    return SQLiteConnection(sqlite_path_from_settings(settings))
