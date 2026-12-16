# Design: rendered documents

#1705 part 5. Builds on the plant model ([plant-model.md](plant-model.md)),
the I/O list ([io-list.md](io-list.md)) and the requirements file
([requirements.md](requirements.md)).

A document is a function of the project's files, so it is never kept beside
them: `naut docs io|spec|all` renders Markdown to stdout, or with `-o dir`
one file each (`io-list.md`, `functional-spec.md`). The package
`internal/docs` takes what the CLI read and hands in (plant, I/O list,
requirements, tags, alarms) and returns text. It imports only the three
format packages (context map), is CLI-only, and the playground never links it.

- **No state in the output.** Sorted or in file order, no date, so the same
  files give the same bytes. Generated documents are not committed to a
  project; the lift-station golden files live in `cmd/naut/testdata/docs`.
- **A missing source is a sentence**, "None in this project.", not an error.
- **I/O list:** modules (driver, connection, channels), then signals (tag,
  the plant's area, address, kind, range, unit, fail state, instrument).
  The tag is the resolved one, so a row that names none shows its default.
- **Functional spec:** the plant (equipment, flows), then each live
  requirement in file order with kind, area, equipment and source, its text,
  the tags it names with role, initial value and unit, and the alarms it
  names with priority and on-delay. Values are read from the tags and alarms,
  never typed into the requirement. The alarm table follows. Alarms are the
  manifest's own definitions; ones a rule generates are not listed yet.
- **FAT procedure (`naut docs fat`):** a trace table (each leaf requirement,
  how it is verified, how many tests); then each leaf with its text and the
  tests that cite it (`reqs.Cited`), as Step / Do / Expected tables with blank
  Result, Initials and Date columns; a `verify: fat` leaf prints its `how:`
  as a list with a blank result row; a leaf no test covers prints NOT COVERED
  (and a blank result row), one with an `allow: REQ005` says it is covered
  through other requirements, and a skipped test is named as not covering.
  Then the I/O checkout sheet (`checkout.yaml`) as a table with the same blank
  columns, and a sign-off page. The CLI words the steps from the suite files
  (`set X to v`, `wait 2s`, `X is true`); the package only lays them out.
  A suite that does not load is an error, since a procedure missing its tests
  would read as requirements nothing checks.
- **HTML (`--format html`):** each document also renders as one self-contained
  printable page (`io-list.html`, `functional-spec.html`, `fat-procedure.html`
  with `-o`), from the same `Project`, through html/template (every value from
  a project file is escaped). Inline CSS only: no script, no external load, no
  font. Black on white; `@page` margins leave the paper size to the printer
  (A4 or Letter); table rows never split across pages; the FAT's Result,
  Initials and Date columns are blank and wide enough to write in; the sign-off
  starts a new page; a running head names the document and project. Print it
  from a browser to get the PDF.
- **Header and introduction (`docs:` in the manifest):** optional company,
  customer, number, revision, date, title and `intro:` (a Markdown file in the
  project, read like other manifest paths: inside the folder, no symlink, not
  empty), shared by the three documents and overridable per document under
  `io:`, `spec:`, `fat:`. The date is typed, never the clock. A shared number
  gets -IO/-FS/-FAT, one set for a document is printed as written. The package
  gets a resolved `Meta` and knows no manifest. Markdown: a list under the title,
  then the file with its headings demoted below `##` (fences untouched). HTML:
  a small table, and the file through a small renderer of its own (paragraphs,
  headings, lists, fenced code, bold, italic, code, http/https/mailto links);
  everything else is escaped text, never raw. `naut check` warns
  (`docs/intro-not-rendered`) of tables, images, raw HTML and other links. No
  `docs:` key: the same bytes as before.
- **Next:** signing a FAT run on the controller (a sealed record like the I/O checkout's)
  is not here; print and sign first.
