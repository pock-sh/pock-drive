"""Small documents generated in code (no committed binaries)."""

from __future__ import annotations

import io

from PIL import Image, ImageDraw

TIMBER = (
    "Timber cladding specification. The facade uses vertical spotted gum boards "
    "with a natural oil finish, fixed over battens with stainless screws. "
)
PLUMBING = (
    "Plumbing riser schedule. Copper water pipes run through the core with "
    "isolation valves at every floor and a backflow prevention device. "
)


def image_bytes(fmt: str, size=(800, 600), color=(200, 40, 40)) -> bytes:
    im = Image.new("RGB", size, color)
    d = ImageDraw.Draw(im)
    d.rectangle([size[0] // 4, size[1] // 4, size[0] * 3 // 4, size[1] * 3 // 4], fill=(30, 30, 200))
    if fmt == "GIF":
        im = im.convert("P")
    out = io.BytesIO()
    im.save(out, fmt)
    return out.getvalue()


def pdf_bytes(pages: list[str]) -> bytes:
    import pymupdf

    doc = pymupdf.open()
    for text in pages:
        page = doc.new_page(width=595, height=842)
        rect = pymupdf.Rect(50, 50, 545, 792)
        page.insert_textbox(rect, text, fontsize=9)
    data = doc.tobytes()
    doc.close()
    return data


def docx_bytes(paragraphs: list[str], table: list[list[str]] | None = None) -> bytes:
    import docx

    doc = docx.Document()
    for p in paragraphs:
        doc.add_paragraph(p)
    if table:
        t = doc.add_table(rows=len(table), cols=len(table[0]))
        for r, row in enumerate(table):
            for c, val in enumerate(row):
                t.cell(r, c).text = val
    out = io.BytesIO()
    doc.save(out)
    return out.getvalue()


def xlsx_bytes(sheets: dict[str, list[list[object]]]) -> bytes:
    import openpyxl

    wb = openpyxl.Workbook()
    wb.remove(wb.active)
    for name, rows in sheets.items():
        ws = wb.create_sheet(name)
        for row in rows:
            ws.append(row)
    out = io.BytesIO()
    wb.save(out)
    return out.getvalue()


def pptx_bytes(slides: list[tuple[str, str, str]]) -> bytes:
    """slides: (title, body, notes)."""
    from pptx import Presentation

    prs = Presentation()
    layout = prs.slide_layouts[1]  # title and content
    for title, body, notes in slides:
        slide = prs.slides.add_slide(layout)
        slide.shapes.title.text = title
        slide.placeholders[1].text = body
        if notes:
            slide.notes_slide.notes_text_frame.text = notes
    out = io.BytesIO()
    prs.save(out)
    return out.getvalue()
