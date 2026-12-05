---
title: Requirements
description: Number what the system must do in requirements.yaml, start each acceptance test's name with the IDs it checks, and let naut check and naut test show which requirements are covered, failing or untested.
---

:::note[Not in a release yet]
Requirements are on `main` and ship in v0.24. The v0.23 releases (v0.23.0, v0.23.1) do not have them, and neither do the VS Code extension and CLI you install today. Build `naut` from `main` to try it.
:::

A control narrative is a list of numbered statements: "R4.1 Low suction for
5 s stops the pumps." In nautilus that list is a file, `requirements.yaml`.
Each acceptance test says which requirements it checks by starting its name
with their IDs. Then:

- `naut check` reports a requirement no test checks, a test that cites an ID
  the file does not have, and a typo in a citation.
- `naut test` ends with a line per requirement that failed or that no test
  covers.

The file is a development file. `naut build` leaves it out of the
controller, as it leaves out the tests.

## Try it

You need `naut` on your `PATH`. Start from the minimal project:

```sh
naut new pumps --template minimal
cd pumps
```

It has one program (`program.st`: `Actuator` is `Setpoint - Sensor`,
clamped to 0–100) and two tests in `pumps_test.yaml`.

### 1. Write the requirements

Create `requirements.yaml` next to `nautilus.yaml`:

```yaml
requirements:
  - id: R1
    title: Actuator
    kind: control
    text: "The actuator drives the sensor toward the setpoint."
  - id: R1.1
    title: Tracks the error
    text: "The actuator output is the setpoint minus the sensor."
    tags: [Actuator, Setpoint, Sensor]
  - id: R1.2
    title: Clamp
    text: "The actuator output stays between 0 and 100."
    tags: [Actuator]
  - id: R2
    title: Panel display
    text: "The panel shows the actuator output."
    verify: fat
    how: "Change the sensor and watch the panel's actuator value follow."
  - id: R3
    title: High sensor alarm
    kind: alarm
    text: "A sensor above 90 for 10 s raises an alarm."
```

Then name it in `nautilus.yaml`: add this line at the end, at the top level
(not indented, like `name:` and `tasks:`):

```yaml
requirements: requirements.yaml
```

### 2. Cite the requirements in the tests

Open `pumps_test.yaml` and put the IDs at the start of the two test names:

```yaml
tests:
  - name: R1.1 R1.2 actuator tracks the error and clamps
    # … steps unchanged …
  - name: R1.2 actuator stays inside its clamp
    # … unchanged …
```

### 3. Check

```sh
naut check
```

```
nautilus.yaml: warning: AGENTS.md's nautilus guidance is older than this naut's — run naut agents to update it (notes outside the nautilus text are kept)
requirements.yaml:19:1: warning: requirement R3 (High sensor alarm) is not covered: no test's name starts with R3 [REQ005]
nautilus.yaml: requirements: 5 requirements, 4 leaves
naut check: 1 file(s), 0 with errors, 2 warning(s)
```

R1.1 and R1.2 are covered. R2 is checked by hand at the FAT, so no test needs
to cite it. R3 has no test yet, so check warns.

The first warning is about `AGENTS.md`, the project's notes for AI coding
assistants. Naming a requirements file adds a section to it. `naut agents`
rewrites only the nautilus part of that file and keeps anything you wrote
outside it.

### 4. Test

```sh
naut test
```

```
pumps_test.yaml
  ok    R1.1 R1.2 actuator tracks the error and clamps
  ok    R1.2 actuator stays inside its clamp

2 tests, 2 passed, 0 failed

requirements: 5, 4 leaves: 2 passed, 1 not covered, 1 FAT
  none   R3    High sensor alarm
```

Only the problems are listed: a requirement with a failing test (`FAIL`) and
one no test covers (`none`). The counts cover the rest. A requirement with no
test never changes the exit code: `naut test` fails only when a test fails.

To run only the tests for some requirements, give `-req` their IDs:

```sh
naut test -req R1
```

```
2 tests, 2 passed, 0 failed

requirements cited by these tests: 2 leaves: 2 passed
  ok     R1.1  Tracks the error (1 of 1 test run)
  ok     R1.2  Clamp (2 of 2 tests run)
```

### 5. Close the gap

Either add the logic and a test whose name starts with `R3`, or give the
reason it has no test yet. For the reason, add an `allow:` line to the R3
entry you already have (the last line here), so it reads:

```yaml
  - id: R3
    title: High sensor alarm
    kind: alarm
    text: "A sensor above 90 for 10 s raises an alarm."
    allow: { REQ005: "checked at the FAT until the alarm logic lands" }
```

`naut check` no longer warns about R3, and `naut test` counts it instead of
listing it:

```
requirements: 5, 4 leaves: 2 passed, 1 FAT, 1 allowed uncovered
```

## IDs

An ID is `R<n>` or `R<n>.<m>`: `R1`, `R12`, `R4.2`. Numbers start at 1 and
have no leading zero, and there are two levels at most.

- `R4.1` is a child of `R4`, and `R4` must be in the file. A parent is a
  heading, and its children are the requirements.
- A requirement with no children is a **leaf**. Tests cite leaves only.
- Never renumber. To remove a requirement, keep its ID and give the reason:
  `- { id: R10, dropped: "Rev C: remote start removed" }`. A new requirement
  gets a new number, even if it comes earlier in the file.

## The file

| Key | Meaning |
|---|---|
| `id` | the ID. Required |
| `title` | a short name, shown by `naut check` and `naut test` |
| `text` | what is required, as the narrative says it. Required (except on a dropped one) |
| `kind` | `mode`, `sequence`, `interlock`, `alarm`, `setpoint`, `control` or `general` (the default). A child takes its parent's |
| `equipment`, `area` | `plant.yaml` ids it applies to (one or a list). Needs `plant:` in the manifest. A child takes its parent's |
| `tags` | the tags it is about. Each must be a tag the project declares |
| `alarms` | the alarm ids it is about. Each must be an alarm the project defines |
| `verify` | `test` (the default): a test must cite it. `fat`: checked by hand at the FAT, and `how:` says how. Leaves only |
| `how` | the FAT step, for `verify: fat` only |
| `doc` | where it came from (`"Narrative rev B §4"`). A child takes its parent's |
| `unverified` | `true` when it could not be read for certain from the source. `naut check` warns until someone checks it and removes the key |
| `dropped` | the reason it was dropped. A dropped requirement has only `id` and `dropped` |
| `allow` | `{ REQ0xx: "reason" }` silences one warning on this requirement |

A requirement refers to tags and alarms and never holds their values: a
setpoint's default stays in the tag's `init:`, an alarm's limit in `alarms:`.

## Citing

A test cites a requirement when its name **starts** with the ID, followed by
a space. Several IDs may lead the name:

```yaml
  - name: R4.2 R9 recovery restarts after 30 s, the alarm waits for a reset
```

The first word that is not an ID ends the list, so `R3 then R4` cites only
R3. A word that looks like an ID but is not one (`R4.1:`, `R4.2,`, `r4.1`,
`R01`, `R1.2.3`) is an error, not silence, and the message says how to
write it:

```
pumps_test.yaml:28:1: error: test "R1.2: actuator stays inside its clamp": "R1.2:" is not cited as a requirement: write it as R1.2, followed by a space [REQ007]
```

That name had to be quoted (`- name: "R1.2: actuator …"`): in YAML, a name
with `: ` in it and no quotes stops the whole test file loading.

A skipped test does not cover its requirements.

## What `naut check` reports

| ID | Kind | When |
|---|---|---|
| REQ001 | error | the file's shape: an unknown key, a bad ID, a missing parent, no `text:`, `verify:`/`how:` misused, a dropped requirement with other keys |
| REQ002 | error | `equipment:` or `area:` is not a `plant.yaml` id, or the manifest names no plant |
| REQ003 | error | `tags:` names a tag that is not declared, or `alarms:` an alarm that does not exist |
| REQ004 | error | a test cites an ID the file does not have, a dropped one, or a parent |
| REQ005 | warning | a leaf to be verified by test that no test covers |
| REQ006 | warning | a requirement marked `unverified: true` |
| REQ007 | error | a test name starts with something that looks like an ID but is not one |
| REQ008 | error | a test file does not load, so coverage is not known (REQ005 is held back) |

Silencing: REQ005 only with `allow:` on its requirement. REQ006 with `allow:`,
or for the whole project with `check: { disable: [REQ006] }` in
`nautilus.yaml`. Errors are never silenced.

## What `naut test` reports

After the summary, when the manifest names a requirements file:

- A leaf **passed** when every test citing it passed, and **failed** when any
  of them failed.
- A `verify: fat` leaf no test cites is counted as **FAT**. One a test cites
  is counted by its tests.
- **Not covered** is what REQ005 is: an allowed one is counted, not listed.
- With `-run` or `-req`, the block lists every requirement the chosen tests
  cite, with how many of its tests ran. A requirement no chosen test cites is
  left out, so there is no list of everything not covered.
- `-req` takes a comma-separated list. A parent selects all its leaves. An ID
  the file does not have, or a dropped one, is a usage error (exit 2).
- If the file cannot be read or has a shape error, the block is replaced by
  one line, such as
  `requirements: not shown, naut check reports REQ001 in requirements.yaml`.
  Run `naut check` to see the problem. With `-json` that line goes to stderr.

`naut test -json` ends with one event per leaf, after the test events:

```json
{"type":"requirement","requirement":"R1.2","status":"passed","tests":2,"ran":2,"failed":0}
```

`status` is `passed`, `failed`, `uncovered` or `fat`; an allowed uncovered
leaf adds `"allowed":true`. The event has a `type` key and no `name` key, so
a reader that looks tests up by name skips it.
