"""Pluggable object storage for the worker: local disk (DRIVE_STORAGE=disk) or
S3-compatible (AWS S3, Cloudflare R2, RustFS, MinIO) via minio-py.
"""

from __future__ import annotations

import hashlib
import io
import os
import ssl
import tempfile
import time
import zlib
from dataclasses import dataclass
from datetime import timedelta
from pathlib import Path
from typing import Callable
from urllib.parse import urlparse

import truststore
import urllib3
from minio import Minio

from .config import Settings
from .metrics import BYTES_READ

READ_CHUNK = 1024 * 1024


@dataclass
class Fetched:
    """An object streamed from storage: sha256 and crc32 of the whole object, and
    (if it was kept) a temp file with its contents."""

    sha256: str
    crc32: int
    size: int
    file: tempfile._TemporaryFileWrapper | None  # type: ignore[name-defined]

    def close(self) -> None:
        if self.file is not None:
            self.file.close()
            self.file = None

    @property
    def path(self) -> str:
        assert self.file is not None
        return self.file.name


class Storage:
    def __init__(self, settings: Settings):
        self.mode = (settings.storage or ("s3" if settings.s3_bucket else "disk")).lower()
        self.tmp_dir = settings.tmp_dir
        self.bucket = settings.s3_bucket
        self.client: Minio | None = None
        self.objects_root: Path | None = None

        if self.mode == "disk":
            root = Path(settings.data_dir).resolve()
            self.objects_root = root / "objects"
            self.tmp_root = root / ".tmp"
            self.objects_root.mkdir(parents=True, exist_ok=True)
            self.tmp_root.mkdir(parents=True, exist_ok=True)
        else:
            url = urlparse(settings.s3_endpoint)
            ctx = truststore.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
            http = urllib3.PoolManager(
                ssl_context=ctx,
                maxsize=max(4, settings.concurrency * 2),
                timeout=urllib3.Timeout(connect=10, read=120),
                retries=urllib3.Retry(total=3, backoff_factor=0.5, status_forcelist=(500, 502, 503, 504)),
            )
            self.client = Minio(
                url.netloc,
                access_key=settings.s3_access_key,
                secret_key=settings.s3_secret_key,
                secure=url.scheme == "https",
                region=settings.s3_region,
                http_client=http,
            )

    def _disk_path(self, key: str) -> Path:
        assert self.objects_root is not None
        if not key or "\x00" in key or key.startswith(("/", "\\")):
            raise ValueError(f"invalid object key: {key!r}")
        parts = key.replace("\\", "/").split("/")
        if any(p == ".." for p in parts):
            raise ValueError(f"invalid object key: {key!r}")
        full = (self.objects_root / Path(*[p for p in parts if p and p != "."])).resolve()
        if full != self.objects_root and self.objects_root not in full.parents:
            raise ValueError(f"object key escapes storage root: {key!r}")
        return full

    def ensure_bucket(self) -> None:
        if self.mode == "disk":
            assert self.objects_root is not None
            self.objects_root.mkdir(parents=True, exist_ok=True)
            return
        assert self.client is not None
        if not self.client.bucket_exists(self.bucket):
            self.client.make_bucket(self.bucket)

    def fetch(
        self,
        key: str,
        keep_up_to: int,
        kind: str = "extract",
        alive: Callable[[], None] | None = None,
        alive_every: float = 60.0,
    ) -> Fetched:
        digest = hashlib.sha256()
        crc = 0
        size = 0
        last = time.monotonic()
        out = tempfile.NamedTemporaryFile(prefix="drive-", dir=self.tmp_dir) if keep_up_to > 0 else None

        if self.mode == "disk":
            p = self._disk_path(key)
            try:
                with p.open("rb") as f:
                    while True:
                        block = f.read(READ_CHUNK)
                        if not block:
                            break
                        digest.update(block)
                        crc = zlib.crc32(block, crc)
                        size += len(block)
                        if alive is not None and time.monotonic() - last >= alive_every:
                            alive()
                            last = time.monotonic()
                        if out is not None:
                            if size > keep_up_to:
                                out.close()
                                out = None
                            else:
                                out.write(block)
            except BaseException:
                if out is not None:
                    out.close()
                raise
        else:
            assert self.client is not None
            try:
                resp = self.client.get_object(self.bucket, key)
            except BaseException:
                if out is not None:
                    out.close()
                raise
            try:
                for block in resp.stream(READ_CHUNK):
                    digest.update(block)
                    crc = zlib.crc32(block, crc)
                    size += len(block)
                    if alive is not None and time.monotonic() - last >= alive_every:
                        alive()
                        last = time.monotonic()
                    if out is not None:
                        if size > keep_up_to:
                            out.close()
                            out = None
                        else:
                            out.write(block)
            except BaseException:
                if out is not None:
                    out.close()
                raise
            finally:
                resp.close()
                resp.release_conn()

        BYTES_READ.labels(kind).inc(size)
        if out is not None:
            out.flush()
            out.seek(0)
        return Fetched(sha256=digest.hexdigest(), crc32=crc, size=size, file=out)

    def get_bytes(self, key: str, limit: int, kind: str = "embed") -> bytes | None:
        if self.mode == "disk":
            p = self._disk_path(key)
            st = p.stat()
            if st.st_size > limit:
                return None
            data = p.read_bytes()
            BYTES_READ.labels(kind).inc(len(data))
            return data
        assert self.client is not None
        stat = self.client.stat_object(self.bucket, key)
        if stat.size is not None and stat.size > limit:
            return None
        resp = self.client.get_object(self.bucket, key)
        try:
            data = resp.read()
        finally:
            resp.close()
            resp.release_conn()
        BYTES_READ.labels(kind).inc(len(data))
        return data

    def presign_get(self, key: str, ttl: timedelta = timedelta(minutes=30)) -> str:
        if self.mode == "disk":
            return str(self._disk_path(key))
        assert self.client is not None
        return self.client.presigned_get_object(self.bucket, key, expires=ttl)

    def put_bytes(self, key: str, data: bytes, content_type: str) -> None:
        if self.mode == "disk":
            dst = self._disk_path(key)
            dst.parent.mkdir(parents=True, exist_ok=True)
            with tempfile.NamedTemporaryFile(dir=self.tmp_root, delete=False) as tf:
                tf.write(data)
                tmp_name = tf.name
            os.replace(tmp_name, dst)
            return
        assert self.client is not None
        self.client.put_object(self.bucket, key, io.BytesIO(data), len(data), content_type=content_type)
