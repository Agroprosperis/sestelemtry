"""Build the one-page monthly work report (Granary Systems template) as a PDF.

    python3 -m venv /tmp/work-report-venv
    /tmp/work-report-venv/bin/pip install reportlab
    /tmp/work-report-venv/bin/python scripts/work_report/build.py \
        docs/reports/work-report/2026-11.json \
        docs/reports/work-report/sestelemetry-report-2026-11.pdf

The content JSON is described in docs/reports/work-report/README.md.
"""

import argparse
import json
from pathlib import Path

from reportlab.lib import colors
from reportlab.lib.pagesizes import A4
from reportlab.lib.styles import ParagraphStyle
from reportlab.lib.units import mm
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.pdfgen import canvas
from reportlab.platypus import Paragraph, Table, TableStyle

REPO = Path(__file__).resolve().parents[2]
LOGO = REPO / "docs/reports/work-report/granary-logo.png"
FONT_DIR = Path("/System/Library/Fonts/Supplemental")

ORANGE = colors.HexColor("#F0440B")
NAVY = colors.HexColor("#061E2E")
BLACK = colors.HexColor("#050505")
BODY = colors.HexColor("#52616D")
STRIPE = colors.HexColor("#F2F3F4")
LINE = colors.HexColor("#CBD2D8")
FOOTER = colors.HexColor("#F1F2F4")
DATE = colors.HexColor("#D3D7DA")

W, H = A4
HEADER_H = 52 * mm
RULE_H = 2.3 * mm
FOOTER_H = 20 * mm
LEFT = 15 * mm
CONTENT_W = 166 * mm
TEXT_X = 74 * mm


def register_fonts(regular: Path, bold: Path) -> None:
    pdfmetrics.registerFont(TTFont("Report", str(regular)))
    pdfmetrics.registerFont(TTFont("Report-Bold", str(bold)))


def draw_header(c: canvas.Canvas, report: dict) -> None:
    c.setFillColor(BLACK)
    c.rect(0, H - HEADER_H, W, HEADER_H, fill=1, stroke=0)
    c.setFillColor(ORANGE)
    c.rect(0, H - HEADER_H - RULE_H, W, RULE_H, fill=1, stroke=0)

    # The logo PNG carries its own black field and the white «systems» line.
    c.drawImage(str(LOGO), 16 * mm, H - 37.35 * mm, width=47 * mm, height=20.35 * mm,
                preserveAspectRatio=True, anchor="c", mask="auto")

    c.setFont("Report-Bold", 7.7)
    c.setFillColor(ORANGE)
    c.drawString(TEXT_X, H - 12 * mm, "ЗВІТ ПРО ВИКОНАНІ РОБОТИ")

    title = Paragraph(report["title"], ParagraphStyle(
        "title", fontName="Report-Bold", fontSize=15.5, leading=16.7, textColor=colors.white))
    title.wrapOn(c, 112 * mm, 34 * mm)
    title.drawOn(c, TEXT_X, H - 40.5 * mm)

    c.setFont("Report", 7.7)
    c.setFillColor(DATE)
    c.drawString(TEXT_X, H - 47.3 * mm, report["period"])


def draw_body(c: canvas.Canvas, report: dict) -> None:
    intro = Paragraph(report["intro"], ParagraphStyle(
        "intro", fontName="Report", fontSize=8.35, leading=10.8, textColor=BODY))
    intro.wrapOn(c, CONTENT_W, 20 * mm)
    intro.drawOn(c, LEFT, H - 75 * mm)

    cell = ParagraphStyle("cell", fontName="Report", fontSize=7.45, leading=9.05, textColor=BODY)
    name = ParagraphStyle("name", parent=cell, fontName="Report-Bold", textColor=NAVY)
    num = ParagraphStyle("num", fontName="Report-Bold", fontSize=7.8, leading=9.2, textColor=ORANGE)
    head = ParagraphStyle("head", fontName="Report-Bold", fontSize=7.6, leading=9.2,
                          textColor=colors.white)

    data = [[Paragraph("№", head), Paragraph("Напрям", head), Paragraph("Виконані задачі", head)]]
    for i, (direction, work) in enumerate(report["rows"], 1):
        data.append([Paragraph(str(i), num), Paragraph(direction, name), Paragraph(work, cell)])

    style = [
        ("BACKGROUND", (0, 0), (-1, 0), NAVY),
        ("VALIGN", (0, 0), (-1, -1), "MIDDLE"),
        ("LEFTPADDING", (0, 0), (-1, -1), 4),
        ("RIGHTPADDING", (0, 0), (-1, -1), 4),
        ("TOPPADDING", (0, 0), (-1, -1), 6),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 6),
        ("LINEBELOW", (0, 1), (-1, -1), 0.45, LINE),
        ("LINEAFTER", (0, 0), (1, 0), 0.35, colors.HexColor("#355060")),
    ]
    style += [("BACKGROUND", (0, i), (-1, i), STRIPE) for i in range(2, len(data), 2)]

    table = Table(data, colWidths=[11 * mm, 45 * mm, 110 * mm], hAlign="LEFT")
    table.setStyle(TableStyle(style))
    _, height = table.wrapOn(c, CONTENT_W, 160 * mm)
    top = H - 84 * mm
    if top - height < FOOTER_H + 8 * mm:
        raise SystemExit(f"table is {height / mm:.0f} mm tall and runs into the footer; "
                         "shorten the rows — the report is one page")
    table.drawOn(c, LEFT, top - height)


def draw_footer(c: canvas.Canvas, report: dict) -> None:
    c.setFillColor(FOOTER)
    c.rect(0, 0, W, FOOTER_H, fill=1, stroke=0)
    c.setStrokeColor(colors.HexColor("#D9DDE1"))
    c.setLineWidth(0.4)
    c.line(0, FOOTER_H, W, FOOTER_H)

    c.setFont("Report", 7.3)
    c.setFillColor(BODY)
    c.drawString(LEFT, 8.5 * mm, "Автор:")
    c.setFont("Report-Bold", 7.3)
    c.setFillColor(NAVY)
    c.drawString(25 * mm, 8.5 * mm, report["author"])

    cx, cy = W - 20 * mm, 10 * mm
    c.setFillColor(ORANGE)
    c.circle(cx, cy, 4.6 * mm, fill=1, stroke=0)
    c.setFillColor(colors.white)
    bolt = c.beginPath()
    for i, (dx, dy) in enumerate([(0.8, 4), (-2, -0.3), (-0.1, -0.3), (-1, -4), (2.3, 0.7), (0.4, 0.7)]):
        (bolt.moveTo if i == 0 else bolt.lineTo)(cx + dx * mm, cy + dy * mm)
    bolt.close()
    c.drawPath(bolt, fill=1, stroke=0)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("content", type=Path, help="report content JSON")
    parser.add_argument("output", type=Path, help="PDF to write")
    parser.add_argument("--font", type=Path, default=FONT_DIR / "Arial.ttf")
    parser.add_argument("--font-bold", type=Path, default=FONT_DIR / "Arial Bold.ttf")
    args = parser.parse_args()

    report = json.loads(args.content.read_text(encoding="utf-8"))
    register_fonts(args.font, args.font_bold)

    c = canvas.Canvas(str(args.output), pagesize=A4)
    c.setTitle("Звіт про виконані роботи — " + report["period"])
    c.setAuthor(report["author"])
    draw_header(c, report)
    draw_body(c, report)
    draw_footer(c, report)
    c.save()
    print(args.output)


if __name__ == "__main__":
    main()
