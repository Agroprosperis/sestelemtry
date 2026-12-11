# Monthly work report (Granary Systems template)

A one-page A4 PDF in Ukrainian that tells the customer what was done on
SESTelemetry over a month. It is not a changelog: eight directions, one or
two sentences each, in the customer's words.

- `granary-logo.png` — the Granary Systems logo. Always this one; the
  Agroprosperis logo in `web/public/` is the app's brand, not the report's.
- `2026-11.json` — the content of the November 2026 report.
- The approved PDFs are not kept in git (the user's rule): the November
  one is the working copy `sestelemetry-report-november-2026.pdf` in the
  repository root, untracked. Compare a new report against it; render new
  ones outside the repository (`/tmp/…`).
- `scripts/work_report/build.py` — renders a content JSON into the PDF.

## Building

```bash
python3 -m venv /tmp/work-report-venv
/tmp/work-report-venv/bin/pip install reportlab pymupdf
/tmp/work-report-venv/bin/python scripts/work_report/build.py \
  docs/reports/work-report/2026-12.json \
  /tmp/sestelemetry-report-2026-12.pdf
```

The fonts default to macOS Arial (`/System/Library/Fonts/Supplemental`);
elsewhere pass `--font` and `--font-bold` with any TTF that has Cyrillic.
The build refuses a table that would run into the footer — shorten the
rows rather than adding a second page.

Check the result by rendering it next to the approved PDF and looking at
both (`pymupdf`: `page.get_pixmap(matrix=pymupdf.Matrix(1.6, 1.6))`).
Extracting the text only proves the words are there, not that the design
matches.

## Content JSON

```json
{
  "title": "Розвиток системи моніторингу<br/>та керування енергетикою<br/>«SESTelemetry»",
  "period": "1–19 листопада 2026 року",
  "intro": "За звітний період реалізовано комплекс оновлень для …",
  "author": "Нешик І. В.",
  "rows": [["Напрям", "Виконані задачі"], …]
}
```

- `title` breaks into three lines with `<br/>`; it is the same every month.
- `period` runs from the 1st to the last day with commits, «1–19 листопада
  2026 року».
- `intro` is one sentence that lists the month's themes.
- `rows` are exactly eight `[direction, work]` pairs, numbered by the
  script. A direction is 2–4 words; the work is at most ~170 characters,
  past tense, «Додано / Реалізовано / Посилено / Підготовлено …».

## Gathering the month

The report covers what was merged into `main`, nothing else:

```bash
git fetch origin
base=$(git rev-list -1 --before='2026-12-01 00:00:00 +0200' origin/main)
git log origin/main --since='2026-12-01 00:00:00 +0200' --no-merges --format='%ad %s' --date=short
git diff --shortstat "$base"..origin/main
git diff --dirstat=files,0 "$base"..origin/main
```

- Leave out uncommitted work and unmerged branches (in November: 23
  locally modified web files and the parked `esvitlo-outages` branch).
- Group the commit subjects by what they give the user, not by package:
  November's 78 commits became ШІ-асистент, прогноз СЕС і план УЗЕ,
  економіка та валюти, генератор, керування СЕС та УЗЕ (edge), якість
  телеметрії, мультиоб'єктність, інтерфейс.
- Write for the customer: no register numbers, PR numbers or package
  names. «Захищений запис SmartLogger: PIN, дозвіл, start/stop», not
  «40381 command while writing».
- The figures (commits, files, migrations) are for the person asking, not
  for the PDF; the template has no place for them.

## Design

Copy the template, not just its structure: the first November attempt had
the right table but a plain centred title, and was rejected.

| Part | Spec |
| --- | --- |
| Header | black `#050505`, 52 mm, full width; orange `#F0440B` rule 2.3 mm under it |
| Logo | `granary-logo.png` at x 16 mm, 17–37 mm from the top, 47 mm wide, straight on the black |
| Kicker | «ЗВІТ ПРО ВИКОНАНІ РОБОТИ», bold 7.7 pt orange, x 74 mm |
| Title | bold 15.5 pt white, three lines, x 74 mm |
| Period | 7.7 pt `#D3D7DA` under the title |
| Intro | 8.35 pt `#52616D`, 15 mm margins |
| Table | header row navy `#061E2E` with white text; columns 11 / 45 / 110 mm; numbers bold orange, directions bold navy, work grey; hairlines `#CBD2D8`, every other row `#F2F3F4` |
| Footer | `#F1F2F4` band 20 mm; «Автор: **Нешик І. В.**» left; orange disc with a white lightning bolt right |
