"""SSRF canary for the LibreOffice conversion (runs only where soffice is).

Documents that link to http://127.0.0.1:<port>/… (an HTML page saved as .doc,
a DOCX with an external linked image sniffed through a .doc name, an ODT
with a linked graphic and a linked section, an RTF with INCLUDEPICTURE /
INCLUDETEXT fields, an ODS with a linked sheet and WEBSERVICE) are converted
the way extract does it; a local server records every request and must see
none.

DRIVE_TEST_OFFICE_UNHARDENED=1 turns the hardening off and asserts the
opposite (the server IS reached), proving the canary can bite."""

from __future__ import annotations

import io
import os
import re
import tempfile
import threading
import zipfile
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest
from PIL import Image

from drive_worker import extract as ex

needs_soffice = pytest.mark.skipif(ex.soffice() is None, reason="LibreOffice not installed")
UNHARDENED = os.environ.get("DRIVE_TEST_OFFICE_UNHARDENED") == "1"


def _png() -> bytes:
    out = io.BytesIO()
    Image.new("RGB", (8, 8), (200, 0, 0)).save(out, "PNG")
    return out.getvalue()


PNG = _png()


class Canary:
    def __init__(self):
        self.hits: list[str] = []
        canary = self

        class H(BaseHTTPRequestHandler):
            def _answer(self):
                canary.hits.append(f"{self.command} {self.path}")
                if self.path.endswith(".png"):
                    body, ctype = PNG, "image/png"
                else:
                    body, ctype = b"<html><body><p>LEAKED internal text</p></body></html>", "text/html"
                self.send_response(200)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                if self.command != "HEAD":
                    self.wfile.write(body)

            do_GET = do_HEAD = do_POST = do_PROPFIND = do_OPTIONS = _answer

            def log_message(self, *a):
                pass

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), H)
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()


@pytest.fixture
def canary():
    c = Canary()
    yield c
    c.close()


def html_as_doc(u: str) -> bytes:
    return (f'<html><head><link rel="stylesheet" href="{u}/html-css.css"></head><body><p>Spec</p>'
            f'<img src="{u}/html-img.png" width="8" height="8"><iframe src="{u}/html-frame.html"></iframe>'
            f"</body></html>").encode()


def docx_linked_image(u: str) -> bytes:
    import docx

    d = docx.Document()
    d.add_paragraph("Spec with a linked picture")
    d.add_picture(io.BytesIO(PNG))
    raw = io.BytesIO()
    d.save(raw)
    src = zipfile.ZipFile(io.BytesIO(raw.getvalue()))
    out = io.BytesIO()
    with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
        for item in src.infolist():
            data = src.read(item.filename)
            if item.filename == "word/document.xml":
                data = re.sub(rb'r:embed="rId\d+"', b'r:link="rIdCanary"', data)
            elif item.filename == "word/_rels/document.xml.rels":
                rel = (f'<Relationship Id="rIdCanary" Type="http://schemas.openxmlformats.org/officeDocument/'
                       f'2006/relationships/image" Target="{u}/docx-img.png" TargetMode="External"/>').encode()
                data = data.replace(b"</Relationships>", rel + b"</Relationships>")
            z.writestr(item, data)
    return out.getvalue()


def _odf(mimetype: str, body: str) -> bytes:
    content = (
        '<?xml version="1.0" encoding="UTF-8"?>'
        '<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" '
        'xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" '
        'xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" '
        'xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0" '
        'xmlns:svg="urn:oasis:names:tc:opendocument:xmlns:svg-compatible:1.0" '
        'xmlns:of="urn:oasis:names:tc:opendocument:xmlns:of:1.2" '
        'xmlns:xlink="http://www.w3.org/1999/xlink" office:version="1.3">'
        f"<office:body>{body}</office:body></office:document-content>"
    )
    manifest = (
        '<?xml version="1.0" encoding="UTF-8"?>'
        '<manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0" manifest:version="1.3">'
        f'<manifest:file-entry manifest:full-path="/" manifest:media-type="{mimetype}"/>'
        '<manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/>'
        "</manifest:manifest>"
    )
    out = io.BytesIO()
    with zipfile.ZipFile(out, "w") as z:
        z.writestr(zipfile.ZipInfo("mimetype"), mimetype)  # stored, first
        z.writestr("META-INF/manifest.xml", manifest, zipfile.ZIP_DEFLATED)
        z.writestr("content.xml", content, zipfile.ZIP_DEFLATED)
    return out.getvalue()


def odt_links(u: str) -> bytes:
    return _odf("application/vnd.oasis.opendocument.text", (
        "<office:text><text:p>Spec</text:p>"
        '<text:p><draw:frame draw:name="pic" svg:width="1cm" svg:height="1cm" text:anchor-type="paragraph">'
        f'<draw:image xlink:href="{u}/odt-img.png" xlink:type="simple" xlink:show="embed" xlink:actuate="onLoad"/>'
        "</draw:frame></text:p>"
        '<text:section text:name="linked">'
        f'<text:section-source xlink:href="{u}/odt-section.html" xlink:type="simple"/>'
        "<text:p>stale</text:p></text:section></office:text>"
    ))


def ods_links(u: str) -> bytes:
    return _odf("application/vnd.oasis.opendocument.spreadsheet", (
        '<office:spreadsheet><table:table table:name="Sheet1">'
        f'<table:table-source xlink:href="{u}/ods-sheet.html" xlink:type="simple" '
        'table:filter-name="calc_HTML_WebQuery" table:table-name="HTML_all" table:mode="copy-all"/>'
        f'<table:table-row><table:table-cell table:formula="of:=WEBSERVICE(&quot;{u}/ods-webservice&quot;)" '
        'office:value-type="string"><text:p>x</text:p></table:table-cell></table:table-row>'
        "</table:table></office:spreadsheet>"
    ))


def rtf_fields(u: str) -> bytes:
    return (
        "{\\rtf1\\ansi{\\fonttbl{\\f0 Arial;}}\\f0 Spec "
        f'{{\\field{{\\*\\fldinst INCLUDEPICTURE "{u}/rtf-pic.png" \\\\d}}{{\\fldrslt }}}} '
        f'{{\\field{{\\*\\fldinst INCLUDETEXT "{u}/rtf-text.html"}}{{\\fldrslt old}}}} '
        f'{{\\field{{\\*\\fldinst HYPERLINK "{u}/rtf-hyperlink"}}{{\\fldrslt link}}}}'
        "\\par}"
    ).encode()


DOCUMENTS = [
    ("html.doc", ".doc", html_as_doc),
    ("docx-linked.doc", ".doc", docx_linked_image),
    ("links.odt", ".odt", odt_links),
    ("links.ods", ".ods", ods_links),
    ("fields.rtf", ".rtf", rtf_fields),
]


@needs_soffice
def test_converted_documents_fetch_nothing(canary, monkeypatch, capsys):
    if UNHARDENED:
        monkeypatch.setattr(ex, "harden_office", lambda profile_dir, env: None)
    per_doc = {}
    for name, ext, make in DOCUMENTS:
        before = len(canary.hits)
        with tempfile.TemporaryDirectory(prefix="ssrf-") as tmp:
            src = os.path.join(tmp, name)
            with open(src, "wb") as f:
                f.write(make(canary.url))
            out = os.path.join(tmp, "out")
            os.mkdir(out)
            try:
                ex.convert_office(src, ext, out, timeout=120)
                ok = "converted"
            except Exception as e:  # what matters here is the network, not the result
                ok = f"{type(e).__name__}"
        per_doc[name] = (ok, canary.hits[before:])
    with capsys.disabled():
        print(f"\n{'UNHARDENED' if UNHARDENED else 'hardened'}: {len(canary.hits)} request(s)")
        for name, (ok, hits) in per_doc.items():
            print(f"  {name:16s} {ok:10s} {len(hits)} {hits}")
    if UNHARDENED:
        assert canary.hits, "canary never reached unhardened: make the documents stronger"
    else:
        assert canary.hits == []


def test_profile_points_every_proxy_at_a_dead_port(tmp_path):
    env: dict[str, str] = {"no_proxy": "localhost"}
    ex.harden_office(str(tmp_path / "p"), env)
    xcu = (tmp_path / "p" / "user" / "registrymodifications.xcu").read_text()
    assert '<prop oor:name="ooInetProxyType" oor:op="fuse"><value>2</value>' in xcu
    assert '<prop oor:name="ooInetNoProxy" oor:op="fuse"><value></value>' in xcu
    assert 'Writer/Content/Update"><prop oor:name="Link" oor:op="fuse"><value>0</value>' in xcu
    assert 'Calc/Content/Update"><prop oor:name="Link" oor:op="fuse"><value>1</value>' in xcu
    assert env["https_proxy"] == env["ALL_PROXY"] == "http://127.0.0.1:9" and env["no_proxy"] == ""
