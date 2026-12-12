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
| `EQUIVALENT-TEXT` | The same behaviour, written differently: a comment or description, whitespace, the letter case of a name, `16#FF` for `255`, a different radix (how a value is displayed, never what it is), a different layout of an FBD diagram. Listed, never hidden. |
| `CHANGED` | Behaviour differs, or the item is on one side only. The detail says what and where. |
| `REFUSED` | The comparison cannot judge it, so it claims nothing: nautilus would not write the item (its reason is given), the export is source-protected, a routine carries online-edit markers, a ladder rung's text is not understood, or an FBD holds something this tool does not know. |
| `NOT-CARRIED` | nautilus has no way to send this kind of item at all (an Add-On Instruction the project never uses, for example). |

Two numbers are never treated as the same unless both value and type match:
`1` is an integer and `1.0` is a real.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Nothing changed. `EQUIVALENT-TEXT` items are listed and still exit 0. |
| 1 | Something is `CHANGED`. |
| 2 | Usage error, or a file that does not parse. |
| 3 | Something is `REFUSED` or `NOT-CARRIED`: the comparison is incomplete, so "nothing changed" is not claimed. Exit 3 wins over 1. |

Only exit 0 means the round trip is clean.

## It fails closed

The comparison reads the parts of the L5X it knows. Everything else is
also compared, as canonical XML, and an item whose XML differs in a part
the comparison does not examine reads `CHANGED`, never `SAME`. Only
documentation text (a description, a comment) is set aside, and it is
reported as `EQUIVALENT-TEXT` when it differs. Whitespace inside quoted
string data counts: two spaces are two characters.

A routine whose `Type` does not match its body, one with pending online
edits, and source-protected code are `REFUSED`: the file cannot say what
is running.

## Projects with more than one task

The Logix target writes one task. A project with several tasks cannot be
written as one program, so the diff does not give up on it. It renders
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
