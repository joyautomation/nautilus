# PLCopen XML fixtures

Hand-built from the PLCopen TC6 XML v2.01 technical document (public, from
plcopen.org). Not exports, not copied from any vendor's or tool's sample
project: every name is synthetic, and nothing here came from a client.

- `plain_st.xml`: data types (enum, struct, array), a function, a function
  block, a program with retain and constant variables, a resource with one
  cyclic task and `globalVars`. ST bodies only.
- `plain_graphical.xml`: one LD, one FBD and one SFC program (a start/stop
  rung, a TON block, a three-step chart with a jump and a non-boolean action).
- `unknown_adddata.xml`: `addData` blocks under an invented namespace. The
  reader must keep them verbatim. They do **not** claim to be CODESYS's
  real element names; those are confirmed against a real export (see
  `docs/design/codesys-interop.md`, "Fixtures") and added beside these.

## What public samples were looked at, and why none is committed

Beremiz and OpenPLC Editor write plain TC6 v2.01, but both projects are
GPL/LGPL, and their sample projects carry that licence. We do not commit
them. They may be used locally through `NAUTILUS_PLCOPEN_CORPUS` (a
directory of real exports, never committed, like `NAUTILUS_L5X_CORPUS`).
The TC6 document itself is "all rights reserved", so its examples are not
copied either; these files are written fresh from the schema's rules.

When a real CODESYS export is made from a synthetic project (needs the free
IDE on a Windows machine), it goes in `codesys/` here with a note naming the
IDE version and the export path (IDE menu or ScriptEngine `export_xml`).
