# Design: the requirements file

#1705 part 3 of the agentic front half. Builds on the plant model
([plant-model.md](plant-model.md)), the I/O list ([io-list.md](io-list.md),
whose §13 fixed the ID shape) and acceptance testing ([testing.md](testing.md)).
Status: **approved by naut-lead (2026-12-04)** after one Fable review (§10). Slice 1 is #1730.

## 0. Why

A control narrative numbers what the system must do: modes, sequences,
interlocks, alarms and setpoints. The eval narratives already do this
(`**R4.1** If PT-101 is below LowSuctionSP for 5 s …`), and their hidden
tests start their names with the IDs they check
(`R4.1 low suction pressure for 5 s stops Auto pumps`). The scorer groups
results by those IDs (tools/agents-eval/score.go).

In a project, the narrative is a Word file next to the code, and nothing
connects the two. An agent that turns the narrative into programs needs to
write down what it read, in one place a person can review. It also needs to
be told which requirements no test checks yet. Later, the functional spec and
the FAT procedure (part 5) are rendered from that place. They are never
written beside it.

## 1. The file

`requirements.yaml` is named once in the manifest, like `plant:` and
`io-list:`:

```yaml
requirements: requirements.yaml
```

```yaml
# requirements.yaml: booster station BS-1 (the eval's synthetic narrative).
# An excerpt: "# …" marks requirements left out here.
requirements:
  - id: R1
    title: Hand-Off-Auto
    kind: mode
    equipment: [P201, P202]
    text: Each pump's Hand-Off-Auto selector decides its mode.
    doc: "Narrative rev B §2"
  - id: R1.1
    title: Off
    text: In Off, the pump's run command is off and its speed reference is 0 Hz.
    tags: [P201_RunCmd, P201_SpeedRef, P202_RunCmd, P202_SpeedRef]
  # … R1.2
  - id: R1.3
    title: Auto
    text: In Auto, the duty logic (R2, R3) decides whether the pump runs.
    allow: { REQ005: "checked through R2 and R3" }

  - { id: R2, title: Pressure control, kind: control, area: Station,
      text: "The station holds discharge pressure at DischargeSP." }
  # … R2.1
  - id: R2.2
    title: Discharge pressure loop
    text: |
      The speed of every pump running in Auto follows one PI controller on
      discharge pressure, setpoint `DischargeSP`. Below setpoint the speed
      rises, above it falls.
    tags: [DischargeSP, PT102]
  # … R2.3 to R3.3

  - { id: R4, title: Low suction, kind: interlock, area: Station,
      text: "Low suction pressure stops the pumps in Auto." }
  - id: R4.1
    title: Low suction trip
    text: |
      If PT-101 is below `LowSuctionSP` for 5 s, or PSL-104 opens, every pump
      in Auto stops and `LowSuctionAlm` latches.
    # LowSuctionAlm is a BOOL the program latches, so it is a tag here. A
    # project that defines an alarm on it in alarms: names that alarm's id
    # as well: alarms: [LowSuctionAlm].
    tags: [LowSuctionSP, PT101, PSL104, LowSuctionAlm]
  # … R4.2 to R7.1

  - id: R8
    title: Beacon
    kind: alarm
    text: The beacon XA-105 is on while any latched alarm is active.
    verify: fat
    how: "Trip low suction at the panel and watch XA-105 light; reset it and watch it go out."

  - { id: R10, dropped: "Rev C: remote start removed" }
```

| Key | Meaning |
|---|---|
| `id` | the requirement's ID (§2). Required |
| `title` | a short name. It becomes the heading in the rendered spec |
| `text` | what is required, as the narrative says it. Markdown. Required unless the requirement is dropped |
| `kind` | `mode`, `sequence`, `interlock`, `alarm`, `setpoint`, `control` or `general`. The spec groups by it. A child requirement inherits it from its parent; the default is `general` |
| `equipment`, `area` | what it applies to: `plant.yaml` equipment ids, or an area id (one id or a list). Inherited like `kind`. Optional, so a project with no plant can have requirements |
| `tags` | the tags it is about (setpoints, inputs, outputs). They are references, checked to exist (§4) the way `plant.yaml`'s `tag:` is (internal/project/plantcheck.go), so sibling files agree: the tag's name case aside, then the member path. A name that is not declared gets a did-you-mean. Any tag the project declares counts: `tags:`, tag files, devices, wiring and the I/O list. A member path (`P201.Running`) counts when the member exists |
| `alarms` | alarm ids it is about: the `id` (which defaults to the tag) of each alarm `naut check` materializes from `alarms:` defs, alarm files and rules. They are references, checked to exist |
| `verify` | `test` (the default): an acceptance test must cite it. `fat`: checked by hand at FAT, with `how:` saying how; no test needs to cite it. Only a leaf takes `verify`, and it is not inherited: on a parent it is REQ001 |
| `how` | for `verify: fat`, the FAT step. Required there, and refused anywhere else |
| `doc`, `unverified` | where it was read (`"Narrative rev B §4"`), or `unverified: true`. This is the I/O list's rule (io-list.md §1.2). Both are optional. `doc` is inherited (a section reference usually covers its children); `unverified` is not, since it marks one statement |
| `dropped` | a reason. The ID stays reserved, and a dropped requirement has only `id` and `dropped` |
| `allow` | `{ REQ0xx: "reason" }` silences one warning on this requirement. Not inherited |

A requirement **refers to** tags and alarms. It never holds their values. A
setpoint's default is the tag's `init:`, and an alarm's limit and delay are in
`alarms:`. The rendered spec (part 5) prints them from there, so a value is
never kept in two places. This settles io-list.md §17: an analog alarm limit
belongs in `alarms:`, and a requirement names the alarm.

File order is document order. IDs are never renumbered, so R11 may come after
R3 when it was added later.

A **leaf** is a requirement with no live children; a **parent** has at least
one. A parent whose children are all dropped is a leaf again. Counts (§5) are
of live requirements: dropped ones are not counted.

## 2. IDs

The shape from io-list.md §13 stands, with these rules:

- **`R<n>` or `R<n>.<m>`**: two levels, as the narratives use. `n` and `m` are
  decimal numbers from 1, with no leading zero (so `R01` is refused).
- **Unique** in the project, compared exactly.
- **Never renumbered or reused.** A requirement that is dropped keeps its ID,
  with `dropped:`, so it cannot be reused by accident, and a test that still
  cites it is an error.
- **`R3.1` needs `R3`** in the file. The parent is the heading in the spec.
- **No area in the ID.** The area is a field. So `R4.1`, not `PS.R4.1`, and
  the eval tasks keep their IDs.

One grammar for every reader. `internal/reqs` exports the pattern and
`Cited(name) []string`, and tools/agents-eval/score.go's `RequirementIDs`
calls it. Today that regex accepts `R1.2.3`; after this change it refuses
three levels. A test pins the two.

## 3. Trace: how a test cites a requirement

**A test cites requirements by starting its name with their IDs**, as the
eval's hidden tests already do. In a `*_test.yaml` file, write the IDs first,
separated by spaces, then the description, with no colon or comma after an ID:

```yaml
tests:
  - name: R4.1 low suction pressure for 5 s stops the Auto pumps
  - name: R4.2 R9 recovery restarts after 30 s, the alarm waits for a reset
```

The leading words that match the ID shape are the citations. The first word
that matches neither the ID shape nor the near-miss pattern below ends them,
so `R3 then R4 later` cites only R3. A near miss does not end them, and is
REQ007. There is
no `covers:` key, so there is only one way to cite.

- It works today, for every test already written in this shape: 58 hidden
  tests in two tasks.
- **A near-miss is an error, not silence.** The prefix's weakness is that
  `R4.1: low suction`, `R4.1 R4.2, foo`, `r4.1 …`, `R01 …` and `R1.2.3 …` cite
  less than they look like they do, and the only symptom would be REQ005 on
  another file. So every word of the leading run is held to a loose pattern
  (any case, any depth, leading zeros, anything stuck on the end). A word
  that matches it but not the strict ID shape is REQ007 at the test's line,
  naming the spelling that cites.
- **A test cites leaves only.** Citing a requirement that has children is
  REQ004 ("R4 has children: cite R4.1 or R4.2"). So "covered" has one meaning,
  and adding R8.1 later turns every test that cites R8 into an error to
  re-point, never into a silent non-citation. No hidden eval test cites a
  parent today.
- **A project adopting requirements renames tests whose names start with an
  ID by accident** (`R1 relay picks up …`). Such a name is REQ004 or, worse,
  covers a real R1. REQ004's message says to rename the test so its first
  word is not an ID, and agents/requirements.md and the guide say so too.
  It applies only once the manifest names `requirements:`.
- The IDs are in every line of `naut test` output. `naut test -req R4` runs
  the tests that cite R4 or any requirement under it, wherever the ID sits in
  the name (`R6.2 R3.3 …` is a test of R3.3). `-run` keeps its regex meaning.
- `acceptance` (stable API) gains no field. The join reads suites through its
  exported `LoadSuite`, `Test.Name`, `Test.Line` and `Suite.Skipped(t, today)`
  (acceptance/skip.go:79). A suite run from Go with `acceptance.Run` has the
  same names.

**Coverage is static.** It is worked out from every suite the project has, not
from what one run executed, so `-run` never makes a requirement look
uncovered. It uses today's skips (`skip-until:` can end one), and ignores
`naut test -no-skip`.

- A **leaf** requirement (one with no children) with `verify: test` is
  **covered** when at least one test that is not skipped cites it.
- A **parent** is covered when every child is covered, by a test, by
  `verify: fat`, or by an `allow:` on REQ005. No test cites a parent (above).
- A **skipped** test does not cover. When it is the only test that cites a
  requirement, the warning says so.

Dry run on the eval narratives against their hidden tests: in booster-station,
one leaf is uncited, R1.3 ("in Auto the duty logic decides"). It is a pointer
to R2 and R3, and the `allow:` above is the intended answer. In blend-skid,
every leaf is cited. The parents are all covered through their children.

## 4. `naut check`

These rules have IDs `REQ0xx`, in one table (`reqs.Rules`) that `allow:`, the
pinned ID list and the schema read, as `iolist.Rules` is. Errors are never
silenced. A warning is silenced on its requirement with `allow:` and a reason.
They run only when the manifest names `requirements:`.

**A suite that does not load** stops coverage from being worked out. With
`requirements:` named, `naut check` reports it as REQ008 (an error, naming
the file and the load error) and reports no REQ005 in that run, rather than
a flood of false "not covered" lines with no cause.

| ID | Kind | Rule |
|---|---|---|
| REQ001 | error | the file: an unknown key (with did-you-mean), a bad ID, a duplicate ID, `R3.1` with no `R3`, no `text`, `how` without `verify: fat` or the reverse, a dropped requirement with other keys |
| REQ002 | error | `equipment`/`area` is not a plant id, or is given with no `plant:` |
| REQ003 | error | `tags` names an undeclared tag, or `alarms` an alarm that does not exist |
| REQ004 | error | a test cites an ID the file does not have, or a dropped one, reported at the test's line in its `_test.yaml` |
| REQ005 | warning | a `verify: test` leaf that no test covers (§3). Only `verify: test` can be uncovered: a `verify: fat` requirement is never REQ005 |
| REQ006 | warning | an `unverified: true` requirement |
| REQ007 | error | a test name that nearly cites (§3): a word of its leading run matches the loose pattern but not the ID shape |
| REQ008 | error | a `_test.yaml` that does not load, so coverage cannot be worked out |

How each is silenced. This follows the I/O list (IO012, IO020):

- **REQ005:** `allow: { REQ005: "reason" }` on the requirement. `check.disable`
  refuses it, as it refuses IO020, because a project-wide switch would hide
  every gap.
- **REQ006:** `allow: { REQ006: "reason" }` on the requirement, or
  `check.disable: [REQ006]` for the project, as IO012 does for an unverified
  I/O row. `unverified:` stays a plain `true`. It marks the row, and does not
  acknowledge it, since the point of the warning is that someone checks it.
- **REQ001 to REQ004, REQ007 and REQ008** are errors, and an error is never silenced.
  REQ007 is an error because its fix is always to reword one test name
  (`R4.1: low suction` to `R4.1 low suction`). A test whose name only looks
  like an ID (`R2-D2 …`) is renamed too. That happens only in a project that
  names `requirements:`.

`naut check` already loads every suite (`expiredSkipWarnings`, check.go), so
REQ004 and REQ005 come from the same walk. A suite that does not load is left
to `naut test`. A project with tests and no `requirements:` gets none of this,
so test names starting with `R2` mean nothing there.

## 5. `naut test`

After the summary line, when the manifest names `requirements:`. This is
booster-station's 26 requirements with no `allow:` on R1.3 and one recovery
test broken:

```
25 tests, 24 passed, 1 failed

requirements: 26, 19 leaves: 17 passed, 1 failed, 1 not covered
  FAIL   R4.2  Recovery after low suction (1 of 2 tests failed)
  none   R1.3  Auto
```

A `verify: fat` leaf that no test cites is counted as `FAT`. One that a test
also cites is counted by its tests.

- A leaf **passed** when every test that cites it passed; it **failed** when
  any of them failed.
- A `verify: fat` leaf is shown as `FAT`, never as not covered.
- **Not covered** is what REQ005 is, so allowed ones are not listed. Coverage
  never changes the exit code. A failing test already does that, and an
  uncovered requirement is check's warning.
- With `-run` or `-req`, the block lists only the requirements the selected
  tests cite, and says how many of each one's tests ran:
  `passed (1 of 3 tests run)`. It lists no "not covered" line.
- `--json` adds one event per requirement, marked by a `type` key so no
  reader mistakes it for a test:
  `{"type":"requirement","requirement":"R4.2","status":"failed","tests":2,"failed":1}`.
  Two readers exist. The extension's test explorer looks each event up by
  `name` (tools/vscode-iec/src/acceptanceTests.ts:184), and the eval's
  `ParseTestJSON` (tools/agents-eval/score.go:375) skips events with no name.
  So a published extension already copes with a newer CLI.
- **The playground** runs `naut test` too (cmd/naut-wasm/exec.go:102). It
  gets no coverage block and no REQ rules in v1: its projects have no
  requirements file, and the wasm budget is tight. Its output says nothing
  about requirements rather than something different.

## 6. Where the code lives

A new context, **Requirements**, is a published language, like the plant model
and the I/O list. The map changes before the code.

- **`internal/reqs`** is a leaf: the standard library and YAML only. It holds
  the format, the ID grammar (`IDPattern`, `Cited`), the tree (parents,
  leaves, inheritance), its own rules, `Rules`, and two functions:
  - `Check(file, Env)`, where `Env` is resolved names handed in: plant
    equipment and area ids, declared tag names, alarm ids, and the
    citations (test name, suite, line, skipped).
  - `Coverage(file, citations, results)`.

  It never imports `acceptance`, `internal/project`, `internal/plant` or a
  runtime package.
- **The manifest** (`internal/project`) gains the `requirements:` key and its
  schema entry, and resolves nothing. It also imports `reqs.Rules`, because
  `check.disable` is validated there (`CheckConfig.Structure`,
  project.go:243): REQ006 is taken and REQ005 refused, as `ioRuleProblem`
  does for IO. That edge goes in the context-map row. So `cmd/naut-wasm`
  grows by the leaf's rule table and ID grammar, a few KB, measured in
  slice 1 against the budget.
- **The CLI** builds `Env` from the loaded project (plant, tags, `AlarmDefs`,
  suites), and runs check through the Diag/emit path from #1725, so every REQ
  diagnostic has its ID and a fix hint. It prints the coverage block in
  `naut test`.
- **tools/agents-eval** calls `reqs.Cited`.
- **The build and the controller.** `requirements.yaml` is left out of the
  embedded project, as the tests are (runcmd.go:1880-1910 skips them with
  fixtures, dotfiles and PKI stores). Requirements without their suites
  would only ever read as uncovered, and the runtime never reads the file.
  The key stays in the embedded manifest and the runtime ignores it. A live
  I/O apply of a manifest whose only change is `requirements:` applies
  nothing and is not refused; like any non-I/O manifest change it gets the
  existing note "the candidate's manifest changes more than its I/O"
  (internal/project/ioconfig.go:789).
- **The JSON schema** for `requirements.yaml` gives the editor completion and
  shape errors. The LSP shows no REQ diagnostics in v1, since it builds its
  diagnostics from the compiler and the writers, not from check.
- **AGENTS.md** gains an `agents/requirements.md` section:
  - read the narrative's numbered statements into `requirements.yaml`, with
    `doc:`;
  - keep the narrative's IDs, and never renumber;
  - start every test name with the IDs it checks;
  - mark what could not be read `unverified: true`;
  - run `naut check` until it reports no REQ error and no REQ005.
- **Glossary rows:**
  - **Requirement:** one numbered statement in `requirements.yaml`.
  - **Cite:** a test's name starts with the ID.
  - **Covered:** §3.
  - **Verification method:** `test` or `fat`.
  - "Requirement" means nothing else in the map today.

## 7. Slices

Each slice is one PR off main, landed before the next is branched.

1. **Format and check.**
   - The context-map row and glossary; `internal/reqs`.
   - `requirements:` in the manifest and its schema, and the
     `requirements.yaml` JSON schema.
   - REQ001–REQ008 in `naut check`, with IDs and fix hints; `check.disable`
     taking REQ006 and refusing REQ005; the wasm size measured.
   - `agents/requirements.md`.
   - score.go on `reqs.Cited`.
   - Acceptance: a testdata fixture built from booster-station: its
     reference project (so the tags exist), its narrative written as a
     `requirements.yaml` with no `equipment:`/`area:` (the task has no
     plant), and its hidden tests as the suite.
     - With the `allow:` on R1.3, check reports no REQ diagnostic.
     - Without it, check reports exactly one: REQ005 on R1.3.
     - A test that cites a dropped ID gets REQ004 at its line, and so does
       one that cites a parent; `R4.1: …` and `R4.1 R4.2, …` get REQ007.
     - A synthetic R20, `verify: fat` with `how:` and no citing test, gives
       no REQ005. Make it `verify: test` and REQ005 fires. (R8 cannot serve:
       a hidden test cites it.)
     - A suite that does not load gives REQ008 and no REQ005.
     - `check.disable: [REQ005]` is refused, and `[REQ006]` is taken.
     - REQ002 has its own small fixture with a `plant.yaml`.
   - Mutation-checked.
2. **`naut test` coverage.**
   - The block, `-req`, the `-run`/`-req` "n of m tests run" lines and the
     `--json` events (`type: requirement`), with both NDJSON readers checked.
   - A test checks that a `verify: fat` leaf no test cites is shown as `FAT`, not
     as not covered.
   - testing.md §4.6 and the guide page.
3. **Dogfood**, after naut-agentic's #1706 3c lands, since lift-station is
   its files:
   - lift-station gets a `requirements.yaml`, and its tests' names get IDs.
   - io-list.md §13 is updated to point here (naut-agentic's file; I send
     the change, it decides).
   - #1707 may add an eval condition where the agent writes
     `requirements.yaml` from the narrative, scored on its ID set. The eval
     owner decides.

Part 5 renders this file. The fields above are what it needs:

- **The spec:** area and equipment, then kind, title and text, with each
  tag's `init` and each alarm's limits read from their own files.
- **The FAT procedure:** for each requirement, its tests (name, given,
  expect), its `how:` steps, and a result column.

## 8. Open questions, each with a default

1. **How a test cites:** the name prefix only (**default**), or a `covers:`
   key. The prefix is what §13 promised and the eval uses. A key would be a
   second way, and would change the stable `acceptance.Test`.
2. **ID depth:** two levels (**default**), or any depth. Narratives use two.
   Any depth is a one-line change later; going the other way breaks files.
   `R1.2.3` in a test name is REQ007, never a silent non-citation.
3. **Area scoping in the ID:** no (**default**). The area is a field.
4. **Uncovered:** a REQ005 warning, silenced only on its row, and it never
   fails `naut test` (**default**). The alternative is an error, which would
   stop an agent's draft at the first untested requirement.
5. **Values:** a requirement only refers to them (**default**). Setpoint
   defaults stay in `init:`, and alarm limits stay in `alarms:`.
6. **A skipped test** does not cover (**default**).
7. **Hand-written Go tests** (`t.Run("R4.1 …")`) do not count in v1
   (**default**). Coverage is static, from YAML suites. A Go project would
   need a registration call, which is a stable-API change.
8. **IDs in code comments** (the eval references write `NETWORK 'TIC-302
   (R4.1)'`) are not checked in v1 (**default**). A later rule could refuse
   an unknown ID in a comment.
9. **One file** per project (**default**). A list of files can come later,
   since the key would take a list.
10. **Plant scope is optional** (**default**). The I/O list requires `plant:`
    (IO001), because a signal is a piece of equipment's. A requirement is
    often about the whole system ("the station is enabled by the operator"),
    and the eval tasks have no `plant.yaml`. So `equipment:`/`area:` are
    optional, and checked against the plant when given (REQ002). The
    alternative is to require `plant:` and an area on every top-level
    requirement, which would put a `plant.yaml` into every eval task first.
11. **The file is left out of the build**, as tests are (**default, changed
    after review**). The headline had it ship, so that `naut pull` would
    return it, but `naut pull` writes program files only
    (cmd/naut/pull.go:17-33). Without its suites the file only reads as
    uncovered.

## 9. Not decided here

- The rendered spec and FAT document, its header (document number,
  revision) and its format (part 5).
- Sign-off of FAT steps. `checkout.yaml` records I/O checkout runs, and a FAT
  run record would be its sibling (part 5).
- Requirements written as logic (a machine-checked "if X for 5 s then Y").
  The tests are the executable form.

## 10. Review 1 (Fable, 2026-12-04): what changed

Verdict: ship after fixes, with no blockers. What was folded in:

1. A suite that does not load is REQ008, and REQ005 is held back in that
   run (§4).
2. REQ007 checks every word of the leading run against a loose pattern, so
   `R4.1 R4.2, …`, `R01` and `R1.2.3` are errors, not silent (§3).
3. A test cites leaves only. Citing a parent is REQ004. `verify` and `allow`
   are not inherited. Leaf and parent are defined, with a parent whose
   children are all dropped counting as a leaf (§1, §3).
4. The slice-1 fixture is buildable: the reference project for the tags, no
   plant scope, a synthetic FAT requirement, and REQ002 on its own fixture
   (§7).
5. `internal/project` imports `reqs.Rules` for `check.disable`, so the wasm
   build grows by a few KB, not by "one string field" (§6).
6. The playground's `naut test` gets no requirements output in v1 (§5).
7. `naut test -req R4` selects by citation, and filtered runs say
   "n of m tests run" (§3, §5).
8. The file is left out of the build. The headline's `naut pull` reason was
   wrong (§6, §8 Q11).
9. A test whose name starts with an ID by accident must be renamed, and
   REQ004's message says so (§3).

Nits folded in:

- the existing `Suite.Skipped` helper;
- coverage uses today's skips and ignores `-no-skip`;
- tags are checked as the plant's are (case aside; slice 1 found the plant's check is case-insensitive, not case-exact as review 1 read it), with a did-you-mean;
- `doc` is inherited;
- a `type` key on the JSON event, and both NDJSON readers are named;
- the live-apply note;
- line references corrected.
