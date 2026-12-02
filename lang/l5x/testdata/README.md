# L5X fixtures

The fixtures, and what each one is for.

## `DemoProgram.L5X` — a partial export, verbatim

A Studio 5000 export of one program (`TargetType="Program"`), byte for byte
as Logix Designer wrote it. This is the shape File → Import takes, and the
shape `partial_import_from_xml_file` takes: a target nested inside a
`Controller` marked `Use="Context"`. It has no BOM, because a partial
export does not carry one.

## `demoline.L5X` / `demoline.v80.L5X` — a real pair, trimmed

Two exports of the same demo project differing by exactly one setpoint
(`HiLevelSP`, 85.0 → 80.0). They are the normalizer's whole reason to
exist: the difference an engineer needs to see is two lines, and one of
those is the redundant L5K copy of the same value.

Trimmed from the originals (1.8 MB each) by dropping all but two entries
of `<DataTypes>` — a controller export ships hundreds of module-defined
and product-defined shapes, none of them project code, and they were
almost the entire file. Everything retained is the exporter's own bytes,
BOM included.

Their `ExportDate` and `LastModifiedDate` already read `(pinned)`: the
capture these came from was normalized by the Python spike that measured
the export-determinism result in `docs/design/logix-target.md` §11. That
is why the normalizer's unit test builds its own input instead of using
these, and these cover the part they can still prove — that a real change
survives normalization.

The originals live in the content repo, at
`assets/capture/n26/fixtures/`.

## `variety.L5X` — hand-built coverage

Not an export. Every shape the reader has to survive, in one small file,
each of them taken from something the development corpus actually
contained:

- a UDT with a nested UDT, an array member, a `STRING` member, and BOOLs
  exported the way Logix exports them — `BIT` members overlaying a hidden
  `SINT` host
- a member named `retain`, which is an IEC keyword and a parse error until
  it is renamed. Four of the 52 files in the development corpus had one.
- a member of `REF_TO_AXIS_VIRTUAL`, a firmware structure with no public
  shape, which must be omitted rather than guessed at
- tags: documented and undocumented, an alias, a `Constant`, an array, a
  `TIMER` (a predefined type no export declares), a `MESSAGE` (no public
  shape), and a program-scoped one
- an operand comment, which is per-bit documentation a browse cannot see
- rungs: nested branches, a one-shot, `?` for an unset operand, a `CPT`
  carrying a whole expression, parallel outputs written as a branch of
  coils, an Add-On Instruction call, and a bare `NOP()`
- an ST routine, to prove it is captured rather than lost

## `ioline.L5X` — a project with I/O modules, verbatim

A whole-project export, byte for byte as Logix Designer v38.01 wrote it
(BOM and CRLF included), of a synthetic project made for #275: a
1756-L85E with a 1756-IB16 in slot 1 and a 1756-OB16E in slot 2 of its
own chassis, and a 1734-AENT (`Remote1`) on its Ethernet port with a
1734-IB8 in slot 1, and four alias tags on their points
(`Local:1:I.Data.0`, `Local:1:I.Data.1`, `Local:2:O.Data.0`,
`Remote1:1:I.Data.0`). It was made on ws-test by importing an L5X whose
modules were stubs (name, catalog number, CIP identity, revision,
parent and slot or IP), building it, and exporting the result: every
connection, configuration tag and module type in it is what Logix
Designer filled in, including the series it appended to two catalog
numbers (`1734-AENT/A`, `1734-IB8/C`). No client data.

## `logixview.L5X` — hand-built, for the read-only Logix view

Not an export. A small project with every routine language and the
shapes the VS Code Logix view has to show:

- a program whose main routine is one ladder rung of `JSR`s, with the
  logic in an FBD routine and an ST routine, the way FBD-heavy projects
  are laid out
- an FBD routine on two sheets using every element kind: `IRef`, `ORef`,
  an Add-On Instruction call, `Block`s (`GT`, `BNOT`, `BAND`, `TONR`,
  `OSRI`) with their backing tags, an `OCon`/`ICon` pair carrying a
  signal between sheets, a `JSR`, a `TextBox` and a `FeedbackWire`
- an Add-On Instruction (`Scaler`) with a ladder body and an ST body, a
  local with External Access None, and two instances: one controller
  tag, one program tag
- a second program, scanned by a periodic task, with a `Count` tag sharing
  its name with the first program's, so scope resolution has something to
  get wrong
- a disabled program no task scans

It is shaped to import into Logix Designer v38 (a bisect on an Echo VM
found what it refuses): the project-file header, `<Modules>` Local entry
and trailing controller elements are `ioline.L5X`'s; every FBD block's
backing tag carries its `<Data>` (Logix's own member layout for
`FBD_COMPARE`, `FBD_TIMER` and the rest, as real exports have it);
compares use the v38 mnemonics (`LE`, not `LEQ`); coils are typed as
what drives them; and there is no SFC routine, because a step needs its
`SFC_STEP` tag (SFC listing is tested inline instead). The wiring syntax
is the export's own (`<Wire FromID ToID ToParam/>`, `FromParam` on a
block's output).

## The corpus that is not here

The reader was developed against ~60 real exports totalling ~30 MB, most
of it client work that cannot be committed. `corpus_test.go` runs the
whole reader over a directory of them on demand:

    NAUTILUS_L5X_CORPUS=/path/to/exports go test ./lang/l5x/
