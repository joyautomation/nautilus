# Design: CODESYS interoperability (PLCopen XML in)

Status: planned (#713). Slices I0-I3 and O0 are scheduled; the object-oriented
language track (O1-O5) waits on a maintainer decision (is `PROPERTY` kept out of nautilus authoring).
Scope: read a PLCopen XML (TC6 v2.01) export, as CODESYS writes it, into a
nautilus project. This is the CODESYS *in* leg of "nautilus converts between
vendors". The CODESYS runtime **target** stays deferred. A PLCopen XML
*writer* is a separate, later issue.

## 1. Shape

- `lang/plcopen`: a vendor-neutral reader of the TC6 document model, in pure
  Go, like `lang/l5x`. It is faithful to the export: every element it does
  not understand, above all `addData`, is kept verbatim so a writer can
  hand it back. It imports only the standard library.
- `codesys/importer`: turns a parsed document into project files, the way
  `logix/importer` does. It is the only place CODESYS spellings appear.
- CLI: `naut codesys import [--project dir] <export.xml>` (and `naut codesys
  info <export.xml>`). `naut import` is already the IT-driver import, so the
  vendor name goes first, as in `naut logix import`.
- Context map: one row, "CODESYS interop", an anti-corruption layer like the
  Logix and Siemens targets. Neither package imports the runtime side.

## 2. What the document carries

Standard TC6: `fileHeader`, `contentHeader`; `types/dataTypes` (struct, enum,
array, subrange, string, derived; CODESYS adds unions through `addData`); `types/pous` (`program`,
`function`, `functionBlock`) with `interface` (`inputVars`, `outputVars`,
`inOutVars`, `localVars`, `tempVars`, `externalVars`, `globalVars`, flags
`constant`, `retain`, `persistent`) and a `body` in ST, IL, LD, FBD or SFC;
SFC `actions`; `instances/configurations/resources` with `task` and
`pouInstance`, and `globalVars`.

Graphical bodies are graphs: every element has a `localId`, and a
`connectionPointIn/connection refLocalId` names its source. LD contacts and
coils carry the variable as a `<variable>` child; FBD blocks carry
`inputVariables`/`outputVariables` keyed by `formalParameter`; SFC has
`step`, `transition`, `selectionDivergence/Convergence`,
`simultaneousDivergence/Convergence`, `jumpStep`, `actionBlock`, `macroStep`;
a POU also carries `actions` and (for SFC) `transitions`, named bodies the
graph refers to.

CODESYS adds its own content in `addData` (methods, properties, interfaces,
inheritance, attributes, folder structure). Public reports (the CODESYS help
and forum) also say that **tasks and device configuration sit under
`addData`** rather than in the standard `resource/task`, and that not
everything survives an export (recipes, fieldbus data). The exact element
names are not assumed here: slice I0b confirms each from a real export before
any code depends on it.

**Not in the export:** the device tree, I/O mapping and fieldbus
configuration, library contents, visualisations. The issue's "device tree
to manifest drivers" cannot come from this file; the report says so and
the drivers are a person's job.

## 3. Mapping and reuse

| Source | Nautilus | Notes |
|---|---|---|
| ST body | `.st` verbatim | the one lossless leg |
| LD | `.ld` rung text | same builder idea as `logix/importer` rungs |
| FBD | `.fbd` netlist text | CFC only if the order is a consistent data-flow order |
| SFC | `.sfc` | conditions and action bodies must be ST; LD/FBD/IL ones are refused with the reason |
| struct / enum / array | `TYPE` (incl. `STRUCT EXTENDS`, #1520) | via `lang/stgen` conventions |
| GVL / `globalVars` | `tags/gvl.st` file-level `VAR_GLOBAL` (#175), `CONSTANT` (#176) | PERSISTENT maps to retained, with a note (it also survives a download) |
| `task` | `tasks:` in `nautilus.yaml` | cyclic only |

Reused from the Logix importer: `Options`, `Note`, `Reasons`, files-by-path
`Project`, the rule that a construct with no nautilus form is left out and
kept as a comment, the file header that says "not deployable as it is", the
`--project` write path, and the corpus test pattern.

## 4. Refusals

Each refusal is worded as our gap with a tracked issue, never as a user rule
(author-once rule): IL bodies, CFC without a data-flow order, SFC macro steps
and non-ST conditions or actions, unions, event/external tasks, raw pointers
and `ADR` outside the mapped patterns (O5), compiled libraries (#193),
SoftMotion/Safety POUs, visualisations.

Language side (O0, ships with the importer): a `METHOD`, `PROPERTY`,
`INTERFACE`, `IMPLEMENTS`, `THIS`, `SUPER`, `REF_TO`, `POINTER TO` or `ADR` in
ST gets a diagnostic that names it, says nautilus does not support it yet, and
points at #713, instead of a generic "expected END_FUNCTION_BLOCK". IEC 61131-3
ed.3 spellings throughout. The importer, meanwhile, imports a POU that uses
none of these and refuses the whole POU (not the whole project) that does,
listing why.

## 5. Fixtures

- Committed now (`lang/plcopen/testdata`): hand-built from the TC6 document;
  plain ST, plain LD/FBD/SFC, and invented-namespace `addData`. Synthetic
  names only.
- Public tool samples (Beremiz, OpenPLC Editor) are GPL/LGPL: local corpus
  only (`NAUTILUS_PLCOPEN_CORPUS`), never committed. The TC6 document's own
  examples are "all rights reserved": not copied.
- Real CODESYS export (I0b): a synthetic project authored in the free IDE on
  a Windows machine, exported through the IDE and ScriptEngine
  (`export_xml`). Waits for the maintainer's OK to install it (EULA).

## 6. Slices

| | What | Size |
|---|---|---|
| I0 | this note, context-map row + rule, hand-built fixtures | S |
| I0b | real CODESYS fixtures, confirmed `addData` names | S-M, blocked on the IDE |
| I1 | `lang/plcopen` reader + `naut codesys info` | M |
| I2 | data types, GVLs, tasks, retain/persistent, the import report | M |
| I3 | ST POUs, whole project, `naut check` passes | M |
| O0 | named diagnostics for the OO constructs | S |
| I4, I5 | LD/FBD, SFC import | L, M (after I3) |
| O1-O5 | the OO language track | waits on a maintainer decision |

Tests per slice fail without the change and are mutation-checked. Round trip
for I3: import, `naut check`, then run the project's `_test.yaml` cases.
