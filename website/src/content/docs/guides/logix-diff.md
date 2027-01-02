---
title: Checking a round trip with naut logix diff
description: Compare an L5X export of a controller with what nautilus would send for the project, item by item, and fail closed on anything it cannot judge.
---

`naut logix diff` answers one question before you send anything to a
controller: *if nautilus wrote this project back, would anything change?*

```sh
naut logix diff controller-export.L5X --project ./my-project
```

It reads files only. It never talks to a controller. The first argument is
an L5X export of the controller; `--project` is the nautilus project
(default: the current directory). nautilus renders the project the way
`naut logix deploy` would, then compares the two on the Logix side: tags,
data types, Add-On Instructions (with their logic), modules, tasks, and
every routine. Ladder is compared rung by rung, structured text by its
tokens, function block diagrams by their blocks and wires.

`--json` prints the whole comparison as one JSON object for scripts and CI;
see [Machine-readable output](/guides/machine-output/).

## Verdicts

Every item gets one verdict. Without `-v` the items that are `SAME` are
left out of the list; they are still counted.

| Verdict | Meaning |
|---|---|
| `SAME` | Identical in everything the comparison reads, and in the XML underneath it. |
| `EQUIVALENT-TEXT` | The same behaviour, written differently: a comment or description, whitespace, the letter case of a name, `16#FF` for `255`, a different layout of an FBD diagram. Listed, never hidden. |
| `CHANGED` | Behaviour differs, or the item is on one side only. The detail says what and where. |
| `REFUSED` | The comparison cannot judge it, so it claims nothing: nautilus would not write the item (its reason is given), the export is source-protected, a routine carries online-edit markers, a ladder rung's text is not understood, or an FBD holds something this tool does not know. |
| `NOT-CARRIED` | nautilus has no way to send this kind of item at all (an Add-On Instruction that is on the controller and in no file of the project, for example). |

Two numbers are never treated as the same unless both value and type match:
`1` is an integer and `1.0` is a real.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Nothing changed in behaviour. `EQUIVALENT-TEXT` items (a comment, spacing, spelling) are listed and still exit 0, and the summary says so. Exit 0 is not "nothing to send": `naut logix deploy` sends a changed comment. |
| 1 | Something is `CHANGED`. |
| 2 | Usage error, or a file that does not parse. |
| 3 | Something is `REFUSED` or `NOT-CARRIED`: the comparison is incomplete, so "nothing changed" is not claimed. Exit 3 wins over 1. |

Only exit 0 means the round trip is clean in behaviour. Read the `EQUIVALENT-TEXT` lines too if you are about to deploy.

## Leaving tag values out

A running controller moves its tag values, so an export taken an hour after
the import differs in every total and counter. `--ignore-values` compares
everything except the values of tags:

```sh
naut logix diff controller-export.L5X --project ./my-project --ignore-values
```

The output always says that values were not compared, and how many tags
differ, or cannot be compared, in their values alone. A tag's type,
description and other attributes are still compared.

A block setting the source states, such as a timer's preset or a literal on an
FBD pin, is a tag value too. With the flag, the diff lists each one that
differs, with both values:

```text
  Line.T1.PRE: upload 5000, project 7000 (routine Line/Ladder)
```

These do not change the exit code, because a preset tuned on the controller
looks the same as one edited in the project. If the settings of a routine
cannot be read, the output names the routine.

What the comparison is enough for depends on what you run next:

| Next step | Is `--ignore-values` enough? |
|---|---|
| An online edit | Yes. It sends no tag values, so a changed preset needs a download. |
| `naut logix write --onto` | Check the listed settings too. It sends a preset the project changed, and its plan says which. |
| A download | **No.** A download can write every value, so run the diff without the flag first. |

## Definitions no program uses

The import keeps the data types and Add-On Instructions no program here uses in
[`definitions.L5X`](/guides/logix-authoring/#definitions-no-program-uses), and
the diff compares them like any other: `SAME` while the controller still has
them as they were. One that a write would refuse is `REFUSED`, with the same
reason. One the project does not keep is `NOT-CARRIED`, or `CHANGED` for a data
type the project lacks altogether. A project imported before there was a
`definitions.L5X` gets it from a fresh import, and the diff says so.

A source-protected Add-On Instruction is kept and written back, but the diff
cannot see what is in it, so it always reads `REFUSED`.

## It fails closed

The comparison reads the parts of the L5X it knows. Everything else is
also compared, as canonical XML, and an item whose XML differs in a part
the comparison does not examine reads `CHANGED`, never `SAME`. Only
documentation text (a description, a comment) is set aside, and it is
reported as `EQUIVALENT-TEXT` when it differs. Whitespace inside quoted
string data counts: two spaces are two characters.

A `DataExchangeId` (on the controller, an alias tag or a module) is
compared by its value: another GUID is `CHANGED`. Logix gives the
controller and each alias tag one when it imports a project that states
none. So one that only the upload has, on the controller or on an alias
tag, is `EQUIVALENT-TEXT` with a note. A write or download of the whole
project gives such an alias another GUID; import the controller again to
record the one it has (`data-exchange-id` in `nautilus.yaml`). A GUID that
only the project has is `CHANGED`, and so is a module's on one side only. The export dates and the
project serial number (`ProjectSN`) belong to the export and the
controller, not the project, and are never compared.

Newer versions of Studio 5000 write a few attributes into every export at the
value that means off: `OpcUaAccess="None"` on a tag,
`SynchronizeRedundancyDataDisabled="false"` on a task and an empty
`OpcUaInfo` on the controller. nautilus does not write them, so an item that
differs only in having them is `EQUIVALENT-TEXT` with a note. At any other
value they are `CHANGED`.

An export also lists, in each data type and Add-On Instruction, the ones it
uses (`<Dependencies>`). Logix makes that list from the definition, and
nautilus does not write it, so it is not compared. A list that names
something the definition itself does not use is `CHANGED`.

A routine whose `Type` does not match its body, one with pending online
edits, and source-protected code are `REFUSED`: the file cannot say what
is running.

## A program with several routines

`naut logix import` makes one nautilus program file per routine. When a
Logix program has more than one routine, or a main routine that only calls
the others, the manifest records which files make up which Logix program,
under `target.logix.programs`:

```yaml
target:
  logix:
    task: MainTask
    continuous: true
    programs:
      - name: Line
        main: MainRoutine
        dispatcher: { sheets: 2, sheet-descriptions: [{ sheet: 1, text: "Calls each routine" }] }
        routines:
          - { name: Ladder, file: "Line_Ladder.ld", at: { sheet: 1, x: 80, y: 40 } }
          - { name: Calc, file: "Line_Calc.st", at: { sheet: 1, x: 300, y: 40 } }
          - { name: Manual, file: "Line_Manual.ld", unscheduled: true }
```

- The routines run in the order of the manifest's `tasks:` list. Moving a
  task entry reorders the calls, and the diff reports the main routine as
  `CHANGED`.
- `dispatcher:` says the main routine only calls the others, one JSR each
  (an FBD sheet of JSRs). It has no file. The diff draws it again from the
  record: the same sheets, page setup, descriptions, text boxes
  (`text-boxes: [{ sheet, x, y, text }]`) and places, with the calls in
  task order. A drawing that differs (another sheet count or size, a call
  drawn elsewhere) is `EQUIVALENT-TEXT`, naming what moved: it changes no
  behaviour.
- A routine the main routine never calls has a file and no task. The
  record marks it `unscheduled: true`. `naut check` reports a file that is
  in no task and not marked, a task file the record does not list, a
  recorded file that is missing, and a `<Program>_…` file the record no
  longer lists.
- A source-protected routine (one the export holds as `<EncodedData>`)
  has no file: naut cannot read it. The import lists it as
  `protected: [Aux]` on its program, counts it ("+ 1 routine
  source-protected, not carried") and notes it. It may be the main routine.
  A routine cannot be both `protected:` and have a `file:`. Nothing that
  routine may name is taken for unused: a tag the program or the controller
  has stays a tag, and an `en_` helper or a one-shot storage bit is kept as
  it is. `naut logix write --onto` an upload keeps the routine as the
  controller has it. A write with no `--onto`, a one-routine write and a
  download name it and say what they leave out. A naut from before this
  release refuses such a manifest: `field protected not found in type
  project.LogixProgram`.
- The program's own tags are tags of the project named `<Program>_<Tag>`,
  marked `logix: { program: <Program> }` in the tag file. They are compared
  as the program's tags, under their own names, with the value,
  description and attributes the tag file gives them (never the upload's).
  A `<Program>_<Tag>` name the project neither marks nor has as a tag is
  refused by name. Two routines of one program that declare the same `VAR`
  are refused by name.
- A timer that several routines share, run by TON alone, is one program tag
  too (`role: state, type: TON, init: { PT: … }`), named `<Program>_<Tag>`
  in each file. Any other shared block of the program's own (a TONR, a
  counter, a MSG, an Add-On Instruction instance) is refused by name. A
  controller-scoped Add-On Instruction instance that routines share is a
  [global instance](/guides/logix-authoring/#an-instance-several-routines-share).

With the record, the diff compares the task, the program's main routine
and its other attributes, every routine and every tag. An item that no
render carries because a routine was refused is `REFUSED` with that
cause, not `CHANGED`. An FBD routine renders without the data types and
Add-On Instructions it uses, so those are `REFUSED` with that cause too.
Unwired JSRs run sheet by sheet, each sheet left to right by X and, at one
X, top to bottom by Y (measured on an emulator, once per case), so their
order is compared. Two at the same X and Y on one sheet are `REFUSED`:
which one runs first has not been measured.

To write such a project back, put it onto the controller's own export:
[`naut logix write --onto`](/guides/logix-authoring/#writing-a-project-back-onto-the-controllers-export).
To change one routine in the running controller, see
[online edit of one routine](/guides/logix-authoring/#online-edit-of-one-routine).
`naut logix deploy --download` and `serve` refuse a project with a `programs:`
record for now, and `naut logix write` refuses one of its routine files alone: written as
one routine's program, it would lose its main routine and its other routines.
`naut logix upload` only reads, so it takes the project.

## Projects with more than one task

A project with several tasks and no `programs:` record cannot be written as
one program, so the diff does not give up on it. It renders
each task's program file on its own and compares every routine, tag, data
type and Add-On Instruction that the renders carry:

- A task's program file is matched to the routine it was imported from,
  by its name, `<Program>_<Routine>`.
- A declaration is judged once, against all the renders together. One that
  only some tasks use is not reported as missing from the others.
- Anything none of the renders carries is `REFUSED`, with the project-wide
  reason ("more than one task"), not `CHANGED`.
- The tasks themselves, and each program's scheduling (its main routine,
  its order in the task), are always `REFUSED` in that case. They are never
  built from the separate renders.

The same applies to a routine nautilus would refuse to write (a rung the
import could not carry, for example): that routine is `REFUSED` with the
writer's own reason, and the rest are still compared.

An Add-On Instruction the import left incomplete refuses every routine
whose render would carry it. When nothing in a render names it (no call,
no other library, no tag of its type), the diff leaves it out of that
render: the Add-On Instruction is `REFUSED` with the import's reason and
the routine is still compared. If the upload has no Add-On Instruction of
that name, the diff lists the block as `REFUSED` on its own line, so it
never reports "nothing changed" while a block is left out. `naut logix write`, `deploy` and `serve`
still refuse the project until the Add-On Instruction is rewritten or
deleted.

## FBD

Function block diagrams are compared by what is in them, not where it sits:
blocks and Add-On Instruction instances, the operands they name, the wires
between them, and each instance's InOut arguments. Positions, element
numbers, sheet numbers, which pins are drawn, and the order the file lists
the elements in are ignored: Studio sorts them on import, so file order is
not run order. What a wire states (one block feeding another) is compared
as part of the wires.

- Two blocks or instances that no wire orders, and that name a common tag,
  may run in either order. That is `REFUSED` ("order not provable"), on
  either side, until the controller's rule for such ties is measured.
- A diagram holding an element or attribute the comparison does not know is
  `REFUSED`. Today that includes off-sheet connectors (`OCon`/`ICon`) and
  feedback wires, which nautilus writes but this comparison does not read
  yet: a routine that uses them is `REFUSED`, never `SAME`.
- A routine with more than one body is `REFUSED`.
- Offline, an FBD program is rendered as its routine only. Its tags, data
  types and Add-On Instructions are not rendered, so they are `REFUSED`
  with that reason.

## Values kept only in L5K

A tag's L5K data is dropped from the comparison only when the Decorated
data beside it is a single plain value (a number or a bool). For anything
with parts (a structure, an array, a string, an Add-On Instruction instance
with local members) the L5K carries what Decorated does not, so it is
compared exactly. A tag whose value is in L5K on one side only is
`REFUSED` ("value only in L5K on one side"), not `SAME`.

## A timer's timing state

Bits 0 to 28 of a `TIMER`'s control word (the first word of its L5K data)
are not compared. That is the controller's internal timing state, which it
keeps for itself while the timer times, so no project can say what it
holds. The control word's other three bits are `EN`, `TT` and `DN`, and
they are compared, in both forms: the writer carries them from the
project's `init:`, and a retentive timer keeps `DN` through a mode change.
`PRE` and `ACC` are compared too, and so is every other type's control
word: a `COUNTER`'s, or a `DINT[3]` that only looks like a timer.

The mask finds a timer wherever its type says one is: a `TIMER` tag, an
element of a `TIMER` array, or a member of a UDT (nested UDTs and array
members included). The UDT's definition comes from the same document.
Where the L5K data isn't the shape that definition gives (a UDT with a
hidden host or `BIT` member, an Add-On Instruction instance, a control
word that isn't a 32-bit decimal), nothing is masked and the comparison is
the exact one.

## A module's I/O data

The data of a module connection's input and output tags is not compared.
It is the module's I/O image, and on a running controller it moves every
scan. Everything else about the module is compared: its attributes, keying
and ports, its configuration tag (input filters, the outputs' Program and
Fault mode states), each connection's RPI and other attributes, and its
`DataExchangeId`. A download's plan reads a module's configuration the
same way, to name a module whose configuration the download would change
(`--change-modules`), and the download keeps the controller's I/O data
rather than send the one the project holds.
