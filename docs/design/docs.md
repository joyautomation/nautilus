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
- **Next:** the FAT procedure (slice 2), HTML and the document header
  (slice 3). Slice 1 prints the project's name only.
