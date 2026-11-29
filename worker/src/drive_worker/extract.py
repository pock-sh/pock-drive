"""Turn file contents into searchable pieces (rows for ``chunks``)."""

from __future__ import annotations

import logging
import mimetypes
import os
import re
import shutil
import signal
import subprocess
import tempfile
import time
import zipfile
from dataclasses import dataclass, field
from typing import Any, Iterator

from . import ocr

log = logging.getLogger(__name__)

try:  # HEIC/HEIF only if the optional plugin happens to be installed.
    from pillow_heif import register_heif_opener  # type: ignore

    register_heif_opener()
    HEIF = True
except Exception:  # pragma: no cover - optional
    HEIF = False

DOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
XLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
PPTX = "application/vnd.openxmlformats-officedocument.presentationml.presentation"

IMAGE_EXT = {".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp", ".tif", ".tiff", ".heic", ".heif"}
IMAGE_MIME = {
    "image/jpeg", "image/png", "image/webp", "image/gif", "image/bmp", "image/tiff",
    "image/heic", "image/heif",
}
DXF_EXT = {".dxf"}
DXF_MIME = {"image/vnd.dxf", "image/x-dxf", "application/dxf", "application/x-dxf"}
IFC_MIME = {"application/x-step", "application/ifc", "model/ifc", "application/x-ifc"}
# Converted by LibreOffice (worker image only) to the OOXML twin, then read as that.
OFFICE_TARGET = {
    ".doc": "docx", ".dot": "docx", ".rtf": "docx", ".odt": "docx", ".wpd": "docx",
    ".xls": "xlsx", ".xlt": "xlsx", ".ods": "xlsx",
    ".ppt": "pptx", ".pps": "pptx", ".pot": "pptx", ".odp": "pptx",
}
OFFICE_MIME = {
    "application/msword": ".doc", "application/rtf": ".rtf", "text/rtf": ".rtf",
    "application/vnd.oasis.opendocument.text": ".odt", "application/vnd.ms-excel": ".xls",
    "application/vnd.oasis.opendocument.spreadsheet": ".ods", "application/vnd.ms-powerpoint": ".ppt",
    "application/vnd.oasis.opendocument.presentation": ".odp",
}
IWORK_EXT = {".pages", ".key", ".numbers"}
IWORK_MIME = {
    "application/vnd.apple.pages", "application/vnd.apple.keynote", "application/vnd.apple.numbers",
    "application/x-iwork-pages-sffpages", "application/x-iwork-keynote-sffkey",
    "application/x-iwork-numbers-sffnumbers",
}
MEDIA_EXT = {
    ".mp4", ".mov", ".m4v", ".mkv", ".webm", ".avi", ".wmv", ".mpg", ".mpeg",
    ".mp3", ".wav", ".m4a", ".aac", ".flac", ".ogg", ".opus", ".wma", ".aif", ".aiff",
}
TEXT_EXT = {
    ".txt", ".md", ".markdown", ".rst", ".csv", ".tsv", ".json", ".jsonl", ".ndjson", ".xml",
    ".yaml", ".yml", ".toml", ".ini", ".cfg", ".conf", ".env", ".log", ".sql", ".html", ".htm",
    ".css", ".scss", ".svg", ".py", ".pyi", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".go",
    ".rs", ".java", ".kt", ".kts", ".swift", ".c", ".h", ".cc", ".cpp", ".hpp", ".cs", ".rb",
    ".php", ".pl", ".lua", ".r", ".scala", ".sh", ".bash", ".zsh", ".ps1", ".bat", ".dockerfile",
    ".tf", ".hcl", ".graphql", ".proto", ".vue", ".svelte", ".usda", ".mtlx", ".tex", ".srt", ".vtt",
}
TEXT_NAMES = {"dockerfile", "makefile", "readme", "license", "caddyfile", "justfile", ".gitignore"}
TEXT_MIME = {
    "application/json", "application/xml", "application/x-yaml", "application/yaml",
    "application/toml", "application/javascript", "application/x-javascript",
    "application/typescript", "application/x-sh", "application/sql", "application/x-ndjson",
    "application/ld+json", "application/x-httpd-php", "image/svg+xml",
}
# Binary formats never worth sniffing as text.
BINARY_EXT = {
    ".zip", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar", ".exe", ".dll", ".so", ".dylib", ".bin",
    ".iso", ".dmg", ".usd", ".usdc", ".usdz", ".glb", ".fbx", ".obj", ".blend", ".psd", ".ai",
    ".dwg", ".rvt", ".rfa", ".ifc", ".doc", ".xls", ".ppt", ".key", ".pages", ".numbers", ".sqlite",
    ".db", ".parquet", ".pem", ".key", ".p12", ".pfx", ".crt", ".der",
}

SNIFF_MAX = 2 * 1024 * 1024


def office_ext(name: str, mime: str) -> str | None:
    """The legacy/OpenDocument office extension LibreOffice should see, if any."""
    ext = os.path.splitext(os.path.basename(name).lower())[1]
    if ext in OFFICE_TARGET:
        return ext
    return OFFICE_MIME.get((mime or "").split(";")[0].strip().lower())


def classify(name: str, mime: str) -> str:
    """Return one of: text, pdf, docx, xlsx, pptx, image, media, dxf, ifc,
    office (legacy/OpenDocument, via LibreOffice), iwork, other, sniff."""
    mime = (mime or "").split(";")[0].strip().lower()
    base = os.path.basename(name).lower()
    ext = os.path.splitext(base)[1]
    if not mime or mime == "application/octet-stream":
        mime = (mimetypes.guess_type(base)[0] or mime or "").lower()
    if mime == "application/pdf" or ext == ".pdf":
        return "pdf"
    if ext in DXF_EXT or mime in DXF_MIME:
        return "dxf"
    if ext == ".ifc" or mime in IFC_MIME:
        return "ifc"
    if ext in IWORK_EXT and ext != ".key" or mime in IWORK_MIME:
        return "iwork"
    if ext == ".key":  # Keynote, or a PEM private key: only a zip is a deck
        return "iwork?"
    if office_ext(name, mime):
        return "office"
    if mime == DOCX or ext == ".docx":
        return "docx"
    if mime == XLSX or ext in (".xlsx", ".xlsm"):
        return "xlsx"
    if mime == PPTX or ext == ".pptx":
        return "pptx"
    if mime in IMAGE_MIME or ext in IMAGE_EXT:
        return "image"
    if mime.startswith(("video/", "audio/")) or ext in MEDIA_EXT:
        return "media"
    if mime.startswith("text/") or mime in TEXT_MIME or ext in TEXT_EXT or base in TEXT_NAMES:
        return "text"
    if ext in BINARY_EXT:
        return "other"
    return "sniff"


def sanitize(text: str) -> str:
    """Postgres text can't hold NUL; drop other C0 controls except tab/newline."""
    return re.sub(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]", "", text)


def looks_textual(sample: bytes) -> bool:
    if not sample or b"\x00" in sample[:8192]:
        return False
    try:
        sample.decode("utf-8")
        return True
    except UnicodeDecodeError as exc:
        # A multibyte char cut off at the end of the sample is fine.
        return exc.start >= len(sample) - 4


def decode_text(data: bytes) -> str:
    if data[:2] in (b"\xff\xfe", b"\xfe\xff"):
        return data.decode("utf-16", errors="replace")
    try:
        return data.decode("utf-8-sig")
    except UnicodeDecodeError as exc:
        if exc.start >= len(data) - 4:  # read cut a multibyte char in half
            return data[: exc.start].decode("utf-8-sig")
        return data.decode("cp1252", errors="replace")


def split_passages(text: str, size: int = 1200, overlap: int = 150) -> list[tuple[int, str]]:
    """Split into ~size-char passages overlapping by ~overlap chars, breaking on
    whitespace where possible. Returns (start offset, passage) pairs."""
    n = len(text)
    out: list[tuple[int, str]] = []
    start = 0
    while start < n:
        end = min(n, start + size)
        if end < n:
            window = text[start:end]
            cut = max(window.rfind("\n\n"), -1)
            if cut < size * 0.5:
                cut = max(window.rfind("\n"), window.rfind(". "), window.rfind(" "))
            if cut >= size * 0.5:
                end = start + cut + 1
        piece = text[start:end].strip()
        if piece:
            out.append((start, piece))
        if end >= n:
            break
        nxt = max(end - overlap, start + 1)
        # Begin the next passage on a word boundary inside the overlap.
        space = text.find(" ", nxt, end)
        if space != -1:
            nxt = space + 1
        start = nxt
    return out


@dataclass
class Piece:
    modality: str
    content: str
    locator: dict[str, Any] = field(default_factory=dict)


class Builder:
    """Collects pieces, enforcing the per-file text and chunk caps."""

    def __init__(self, max_chunks: int, max_chars: int, size: int, overlap: int, settings=None):
        self.max_chunks, self.max_chars = max_chunks, max_chars
        self.settings = settings
        self.size, self.overlap = size, overlap
        self.pieces: list[Piece] = []
        self.chars = 0
        self.truncated = False

    @property
    def full(self) -> bool:
        return len(self.pieces) >= self.max_chunks or self.chars >= self.max_chars

    def add(self, modality: str, content: str, locator: dict[str, Any] | None = None) -> bool:
        if self.full:
            self.truncated = True
            return False
        content = sanitize(content).strip()
        if not content:
            return True
        room = self.max_chars - self.chars
        if len(content) > room:
            content, self.truncated = content[:room], True
        self.pieces.append(Piece(modality, content, locator or {}))
        self.chars += len(content)
        return not self.full

    def add_text(self, text: str, locator: dict[str, Any] | None = None) -> bool:
        """Split ``text`` into passages with a ``char`` offset in the locator.
        For paged formats (``locator`` given) the offset is only added when the
        unit (page, slide, ...) needs more than one passage."""
        base = dict(locator or {})
        passages = split_passages(sanitize(text), self.size, self.overlap)
        for start, passage in passages:
            loc = dict(base)
            if not base or len(passages) > 1:
                loc["char"] = start
            if not self.add("text", passage, loc):
                return False
        return True


# --- per-format extractors -------------------------------------------------------


def extract_text_file(path: str, b: Builder) -> None:
    with open(path, "rb") as fh:
        # Up to 4 bytes per char for UTF-8, so this always covers the char cap.
        data = fh.read(b.max_chars * 4)
    text = decode_text(data)[: b.max_chars]
    b.add_text(text)


# A page with less text than this but a picture on it is treated as scanned.
OCR_TEXT_BELOW = 80
# Scans are drawn at up to 300 dpi, longest side at most this many pixels.
OCR_PAGE_PX = 3500
# All OCR for one document stops after this many seconds.
OCR_DOC_BUDGET = 600.0


def _ocr_enabled(b: Builder) -> bool:
    s = b.settings
    return s is not None and getattr(s, "ocr", False) and ocr.available()


def _page_scan(page) -> "ocr.Image.Image":
    import pymupdf
    from PIL import Image

    r = page.rect
    zoom = min(300 / 72, OCR_PAGE_PX / max(1.0, r.width, r.height))
    pix = page.get_pixmap(matrix=pymupdf.Matrix(zoom, zoom), colorspace=pymupdf.csGRAY, alpha=False)
    return Image.frombytes("L", (pix.width, pix.height), pix.samples)


def extract_pdf(path: str, b: Builder) -> None:
    """Text per page; pages without a text layer but with a picture (scans)
    are OCRed when tesseract is there, with ``"ocr": true`` in the locator."""
    import pymupdf

    s = b.settings
    use_ocr = _ocr_enabled(b)
    ocr_pages, ocr_until = 0, time.monotonic() + OCR_DOC_BUDGET
    with pymupdf.open(path) as doc:
        if doc.needs_pass and not doc.authenticate(""):
            log.info("pdf is password protected; filename only")
            return
        for i, page in enumerate(doc, start=1):
            text = page.get_text("text") or ""
            text = re.sub(r"[ \t]+", " ", text)
            if (use_ocr and len(text.strip()) < OCR_TEXT_BELOW and ocr_pages < s.ocr_max_pages
                    and time.monotonic() < ocr_until and page.get_images(full=False)):
                ocr_pages += 1
                found = ocr.ocr_image(_page_scan(page), s.ocr_lang, s.ocr_timeout, s.tmp_dir)
                if found is not None:
                    if len(found.text) > len(text.strip()):
                        if not b.add_text(found.text, {"page": i, "ocr": True}):
                            return
                        continue
            if text.strip() and not b.add_text(text, {"page": i}):
                return


def _docx_blocks(doc) -> Iterator[str]:
    from docx.table import Table

    items = doc.iter_inner_content() if hasattr(doc, "iter_inner_content") else doc.paragraphs
    for item in items:
        if isinstance(item, Table):
            for row in item.rows:
                cells = [c.text.strip() for c in row.cells]
                # Merged cells repeat; drop consecutive duplicates.
                dedup = [c for j, c in enumerate(cells) if c and (j == 0 or c != cells[j - 1])]
                if dedup:
                    yield " | ".join(dedup)
        else:
            yield item.text


def extract_docx(path: str, b: Builder) -> None:
    import docx

    doc = docx.Document(path)
    buf: list[str] = []
    buf_len, first = 0, 0
    for i, para in enumerate(_docx_blocks(doc)):
        para = para.strip()
        if not para:
            continue
        if len(para) > b.size:
            if buf and not b.add("text", "\n".join(buf), {"paragraph": first}):
                return
            buf, buf_len = [], 0
            if not b.add_text(para, {"paragraph": i}):
                return
            continue
        if buf and buf_len + len(para) > b.size:
            if not b.add("text", "\n".join(buf), {"paragraph": first}):
                return
            buf, buf_len = [], 0
        if not buf:
            first = i
        buf.append(para)
        buf_len += len(para) + 1
    if buf:
        b.add("text", "\n".join(buf), {"paragraph": first})


def _cell(v: Any) -> str:
    if v is None:
        return ""
    if isinstance(v, float) and v.is_integer():
        return str(int(v))
    return str(v).strip()


def extract_xlsx(path: str, b: Builder) -> None:
    import openpyxl

    # A file object, not the path: openpyxl refuses paths without an .xlsx suffix.
    fh = open(path, "rb")
    wb = openpyxl.load_workbook(fh, read_only=True, data_only=True)
    try:
        for ws in wb.worksheets:
            header = f"Sheet: {ws.title}"
            buf: list[str] = []
            buf_len, first_row = 0, 1
            for r, row in enumerate(ws.iter_rows(values_only=True), start=1):
                cells = [_cell(v) for v in row]
                while cells and not cells[-1]:
                    cells.pop()
                if not any(cells):
                    continue
                line = "\t".join(cells)[: b.size]
                if buf and buf_len + len(line) > b.size:
                    if not b.add("text", header + "\n" + "\n".join(buf), {"sheet": ws.title, "row": first_row}):
                        return
                    buf, buf_len = [], 0
                if not buf:
                    first_row = r
                buf.append(line)
                buf_len += len(line) + 1
            if buf:
                if not b.add("text", header + "\n" + "\n".join(buf), {"sheet": ws.title, "row": first_row}):
                    return
            elif not b.add("text", header, {"sheet": ws.title}):
                return
    finally:
        wb.close()
        fh.close()


def _shape_texts(shapes) -> Iterator[str]:
    for shape in shapes:
        if getattr(shape, "shape_type", None) == 6 and hasattr(shape, "shapes"):  # group
            yield from _shape_texts(shape.shapes)
            continue
        if getattr(shape, "has_text_frame", False) and shape.has_text_frame:
            text = shape.text_frame.text.strip()
            if text:
                yield text
        if getattr(shape, "has_table", False) and shape.has_table:
            for row in shape.table.rows:
                cells = [c.text.strip() for c in row.cells if c.text.strip()]
                if cells:
                    yield " | ".join(cells)


def extract_pptx(path: str, b: Builder) -> None:
    from pptx import Presentation

    prs = Presentation(path)
    for n, slide in enumerate(prs.slides, start=1):
        parts = list(_shape_texts(slide.shapes))
        if slide.has_notes_slide:
            notes = slide.notes_slide.notes_text_frame
            if notes is not None and notes.text.strip():
                parts.append("Notes: " + notes.text.strip())
        text = "\n".join(parts)
        if text.strip() and not b.add_text(text, {"slide": n}):
            return


def extract_dxf(path: str, b: Builder) -> None:
    from .aectext import dxf_text

    for section, text in dxf_text(path):
        if not b.add_text(text, {"section": section}):
            return


def extract_ifc(path: str, b: Builder) -> None:
    from .aectext import ifc_text

    for section, text in ifc_text(path):
        if not b.add_text(text, {"section": section}):
            return


class Unavailable(Exception):
    """The converter this format needs isn't installed here."""


def soffice() -> str | None:
    return shutil.which("soffice") or shutil.which("libreoffice")


# LibreOffice fetches what a document links to (images, sections, fields,
# OLE/DDE links, media) while it loads, so an uploaded file could make the
# worker GET internal URLs and index the answer (SSRF). Each conversion's
# profile therefore starts with: every proxy pointed at a closed local port
# with no exceptions, untrusted referer links blocked, active content and
# macros off, and Writer/Calc link updates set to never (their enums differ:
# Writer 0 = never, 1 = on request, 2 = always; Calc 0 = always, 1 = never,
# 2 = on request). The process's proxy environment points there as well, for
# libcurl. tests/test_office_ssrf.py is the canary.
DEAD_PROXY_HOST, DEAD_PROXY_PORT = "127.0.0.1", 9  # discard port: nothing listens
_OFFICE_SETTINGS = (
    ("/org.openoffice.Inet/Settings", "ooInetProxyType", "int", "2"),  # 2 = manual
    ("/org.openoffice.Inet/Settings", "ooInetHTTPProxyName", "string", DEAD_PROXY_HOST),
    ("/org.openoffice.Inet/Settings", "ooInetHTTPProxyPort", "int", str(DEAD_PROXY_PORT)),
    ("/org.openoffice.Inet/Settings", "ooInetHTTPSProxyName", "string", DEAD_PROXY_HOST),
    ("/org.openoffice.Inet/Settings", "ooInetHTTPSProxyPort", "int", str(DEAD_PROXY_PORT)),
    ("/org.openoffice.Inet/Settings", "ooInetFTPProxyName", "string", DEAD_PROXY_HOST),
    ("/org.openoffice.Inet/Settings", "ooInetFTPProxyPort", "int", str(DEAD_PROXY_PORT)),
    ("/org.openoffice.Inet/Settings", "ooInetNoProxy", "string", ""),
    ("/org.openoffice.Office.Common/Security/Scripting", "BlockUntrustedRefererLinks", "boolean", "true"),
    ("/org.openoffice.Office.Common/Security/Scripting", "DisableActiveContent", "boolean", "true"),
    ("/org.openoffice.Office.Common/Security/Scripting", "MacroSecurityLevel", "int", "3"),
    ("/org.openoffice.Office.Common/Security/Scripting", "DisableMacrosExecution", "boolean", "true"),
    ("/org.openoffice.Office.Writer/Content/Update", "Link", "short", "0"),  # Writer: never
    ("/org.openoffice.Office.Calc/Content/Update", "Link", "int", "1"),  # Calc: never
)
_PROXY_ENV = ("http_proxy", "https_proxy", "ftp_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "FTP_PROXY", "ALL_PROXY")


def office_registry() -> str:
    """registrymodifications.xcu for a locked-down conversion profile."""
    items = "".join(
        f'<item oor:path="{path}"><prop oor:name="{name}" oor:op="fuse">'
        f"<value>{value}</value></prop></item>\n"
        for path, name, _, value in _OFFICE_SETTINGS
    )
    return (
        '<?xml version="1.0" encoding="UTF-8"?>\n'
        '<oor:items xmlns:oor="http://openoffice.org/2001/registry" '
        'xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">\n'
        f"{items}</oor:items>\n"
    )


def harden_office(profile_dir: str, env: dict[str, str]) -> None:
    """Write the locked-down profile and proxy env for one conversion."""
    user = os.path.join(profile_dir, "user")
    os.makedirs(user, exist_ok=True)
    with open(os.path.join(user, "registrymodifications.xcu"), "w", encoding="utf-8") as f:
        f.write(office_registry())
    dead = f"http://{DEAD_PROXY_HOST}:{DEAD_PROXY_PORT}"
    for k in _PROXY_ENV:
        env[k] = dead
    env["no_proxy"] = env["NO_PROXY"] = ""


def convert_office(path: str, ext: str, out_dir: str, timeout: float) -> tuple[str, str]:
    """LibreOffice headless: legacy/OpenDocument -> OOXML in ``out_dir``.
    Returns (kind, converted path). Own locked-down profile per call (no
    network, see above; concurrent conversions can't share one), whole
    process group killed on timeout."""
    exe = soffice()
    if exe is None:
        raise Unavailable("LibreOffice (soffice) is not installed")
    target = OFFICE_TARGET[ext]
    src = os.path.join(out_dir, "source" + ext)
    os.symlink(os.path.abspath(path), src)
    profile_dir = os.path.join(out_dir, "profile")
    profile = "file://" + profile_dir
    env = {k: v for k, v in os.environ.items() if not k.startswith("DRIVE_")}
    env["HOME"] = out_dir
    harden_office(profile_dir, env)
    proc = subprocess.Popen(
        [exe, f"-env:UserInstallation={profile}", "--headless", "--norestore", "--nolockcheck",
         "--nodefault", "--convert-to", target, "--outdir", out_dir, src],
        stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, env=env,
        start_new_session=True,
    )
    try:
        proc.communicate(timeout=timeout)
    except subprocess.TimeoutExpired:
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except (ProcessLookupError, PermissionError):
            proc.kill()
        proc.communicate()
        raise TimeoutError(f"LibreOffice took over {timeout:.0f}s") from None
    out = os.path.join(out_dir, "source." + target)
    if not os.path.exists(out) or os.path.getsize(out) == 0:
        raise ValueError(f"LibreOffice produced no {target}")
    return target, out


def extract_office(path: str, b: Builder, ext: str) -> None:
    s = b.settings
    if s is not None and os.path.getsize(path) > s.office_max_bytes:
        raise Unavailable("too large to convert")
    with tempfile.TemporaryDirectory(prefix="drive-office-", dir=getattr(s, "tmp_dir", None)) as tmp:
        kind, converted = convert_office(path, ext, tmp, getattr(s, "office_timeout", 120.0))
        {"docx": extract_docx, "xlsx": extract_xlsx, "pptx": extract_pptx}[kind](converted, b)


IWORK_PDF = ("QuickLook/Preview.pdf", "preview.pdf")


def extract_iwork(path: str, b: Builder) -> None:
    """Pages/Keynote/Numbers are zips; older ones carry a QuickLook PDF with
    the document's text. Newer ones only have preview JPEGs, which the
    preview step turns into a thumbnail (embedded as a picture)."""
    if not zipfile.is_zipfile(path):
        return
    with zipfile.ZipFile(path) as zf:
        names = {n.lower(): n for n in zf.namelist()}
        member = next((names[n.lower()] for n in IWORK_PDF if n.lower() in names), None)
        if member is None or zf.getinfo(member).file_size > 256 * 1024 * 1024:
            return
        with tempfile.NamedTemporaryFile(suffix=".pdf", dir=getattr(b.settings, "tmp_dir", None)) as tmp:
            with zf.open(member) as src:
                shutil.copyfileobj(src, tmp)
            tmp.flush()
            extract_pdf(tmp.name, b)


def extract_image_text(path: str, b: Builder) -> None:
    """Text in a picture (screenshot, scanned sheet, photographed markup) as
    passages with ``"ocr": true``, when it has legible words."""
    if not _ocr_enabled(b):
        return
    s = b.settings
    found = ocr.ocr_file(path, s.ocr_lang, s.ocr_timeout, s.tmp_dir)
    if found is not None:
        b.add_text(found.text, {"ocr": True})


def check_image(path: str) -> tuple[int, int] | None:
    from PIL import Image

    try:
        with Image.open(path) as im:
            im.verify()
        with Image.open(path) as im:
            return im.size
    except Exception:
        return None


@dataclass
class Extraction:
    kind: str
    pieces: list[Piece]
    truncated: bool = False
    note: str = ""


def extract(path: str | None, name: str, mime: str, settings, size: int = 0) -> Extraction:
    """Extract pieces from the file at ``path`` (None when the object was too big
    to keep). Never raises for bad content: unreadable files fall back to a
    filename chunk so they remain keyword-findable."""
    kind = classify(name, mime)
    b = Builder(settings.max_chunks, settings.max_text_chars, settings.chunk_chars, settings.chunk_overlap, settings)
    note = ""
    if kind == "media":
        # The media job (jobs/media.py) adds frames, sound and transcripts.
        b.add("text", name, {"filename": True})
        return Extraction(kind, b.pieces)
    if kind == "iwork?":
        kind = "iwork" if path is not None and zipfile.is_zipfile(path) else "other"
    if path is not None and kind == "sniff":
        with open(path, "rb") as fh:
            sample = fh.read(8192)
        kind = "text" if size <= SNIFF_MAX and looks_textual(sample) else "other"
    elif kind == "sniff":
        kind = "other"
    if path is None and kind != "other":
        note = "too large to extract"
    elif kind == "image":
        if check_image(path) is not None:
            b.add("image", os.path.basename(name) or name, {})
            extract_image_text(path, b)
        else:
            note = "image unreadable"
    elif kind != "other":
        fn = {
            "text": extract_text_file,
            "pdf": extract_pdf,
            "docx": extract_docx,
            "xlsx": extract_xlsx,
            "pptx": extract_pptx,
            "dxf": extract_dxf,
            "ifc": extract_ifc,
            "iwork": extract_iwork,
            "office": lambda p, bb: extract_office(p, bb, office_ext(name, mime) or ""),
        }[kind]
        try:
            fn(path, b)
        except Unavailable as exc:
            log.info("extraction skipped", extra={"format": kind, "reason": str(exc)})
            note = f"{kind}: {exc}"
            b.pieces.clear()
            b.chars = 0
        except Exception as exc:  # corrupt / unsupported file content
            log.warning("extraction failed; falling back to filename", extra={"format": kind, "error_type": type(exc).__name__})
            log.debug("extraction failure detail", extra={"name": name, "error": str(exc)})
            note = f"{kind} unreadable"
            b.pieces.clear()
            b.chars = 0
    if not b.pieces:
        b.add("text", name, {"filename": True})
    return Extraction(kind, b.pieces, b.truncated, note)


def with_summary(ex: Extraction, texts: list[str], settings) -> Extraction:
    """Put a converter's description of the file first (a model's title,
    category, levels, materials...). For binary formats it replaces the
    filename stand-in; text formats keep their own passages after it."""
    b = Builder(settings.max_chunks, settings.max_text_chars, settings.chunk_chars, settings.chunk_overlap)
    for text in texts:
        if len(text) <= b.size:
            b.add("text", text, {})
        else:  # a drawing's text (DWG): passages, like any long text
            b.add_text(text)
    if not b.pieces:
        return ex
    for p in ex.pieces:
        if not p.locator.get("filename"):
            b.add(p.modality, p.content, p.locator)
    return Extraction(ex.kind, b.pieces, ex.truncated or b.truncated, ex.note)


# Preview formats whose picture is worth embedding when the file has no
# content vector of its own: drawings, models, point clouds, camera raw, video
# posters, iWork previews, SketchUp/Rhino/Blender thumbnails.
PICTURE_FORMATS = {"dxf", "dwg", "ifc", "model", "las", "e57", "raw", "video", "iwork", "embedded"}


def with_picture(ex: Extraction, fmt: str | None, has_picture: bool, name: str) -> Extraction:
    """Add an ``image`` chunk for the preview picture (``{"thumbnail": true}``;
    the embed job reads the preview/thumbnail derivative) so a file is found by
    what it looks like. Only for picture formats, or any file whose only chunk
    is its name; never when the file already has an image chunk."""
    if not has_picture or any(p.modality == "image" for p in ex.pieces):
        return ex
    name_only = all(p.locator.get("filename") for p in ex.pieces)
    if fmt not in PICTURE_FORMATS and not name_only:
        return ex
    # The picture chunk's content is the name (as for images), so it replaces
    # the filename stand-in; it goes first, ahead of any converter summary.
    picture = Piece("image", os.path.basename(name) or name, {"thumbnail": True})
    pieces = [p for p in ex.pieces if not p.locator.get("filename")]
    return Extraction(ex.kind, [picture] + pieces, ex.truncated, ex.note)
