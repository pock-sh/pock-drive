from __future__ import annotations

import pytest
from drive_worker.config import Settings
from drive_worker.storage import Storage


def test_disk_storage_roundtrip(tmp_path):
    settings = Settings(database_url="file:test.db", storage="disk", data_dir=str(tmp_path))
    st = Storage(settings)
    st.ensure_bucket()

    st.put_bytes("blobs/a/hello.txt", b"hello world", "text/plain")
    assert st.get_bytes("blobs/a/hello.txt", 1024) == b"hello world"
    assert st.get_bytes("blobs/a/hello.txt", 4) is None

    fetched = st.fetch("blobs/a/hello.txt", keep_up_to=1024)
    try:
        assert fetched.size == 11
        assert fetched.file is not None
        assert fetched.file.read() == b"hello world"
    finally:
        fetched.close()

    assert st.presign_get("blobs/a/hello.txt").endswith("/objects/blobs/a/hello.txt")

    with pytest.raises(ValueError):
        st.put_bytes("../escape.txt", b"nope", "text/plain")
