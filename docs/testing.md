# Testing

Control logic gets acceptance tests, with no Go and no toolchain. Tests
live in `*_test.yaml` beside `nautilus.yaml`, and `naut test` runs
them.

```sh
naut test           # run every *_test.yaml in the project
naut test -v        # with the virtual time each test covered
naut test -run re   # only tests whose name matches
naut test -json     # one NDJSON event per test, for editors and CI
```

- [Why virtual time](#why-virtual-time)
- [A test file](#a-test-file)
- [Steps and time](#steps-and-time)
- [`given` — setting the world](#given--setting-the-world)
- [Expectations](#expectations)
- [Skipping a test](#skipping-a-test)
- [Freezing tasks](#freezing-tasks)
- [Reading a failure](#reading-a-failure)
- [In the editor](#in-the-editor)
- [In CI](#in-ci)
- [From a Go project](#from-a-go-project)
- [What these tests cannot do](#what-these-tests-cannot-do)
- [Against a Logix controller](#against-a-logix-controller)

## Why virtual time

A PLC test that loops the scan a hundred times covers a few hundred
*microseconds* of process time. That is why control-logic tests, when they
exist at all, only ever assert direction — "the heater turns on when it's
cold" — and never a delay, a debounce, or a settling time. The interesting
properties are all time-dependent, and a wall clock puts them out of reach.

`naut test` runs the resource on a **virtual clock**. Both clocks a
program can observe follow it:

- the measured scan-to-scan `dt` bound to `dt-tag`, which every PI loop,
  integrator, and ramp integrates against;
- the millisecond base `TON` / `TOF` / `TP` count from, and every block
  built on them.

So `advance: 10s` runs ten seconds of process time, exactly, in well under
a millisecond. A ten-second on-delay is an ordinary thing to assert:

```yaml
  - name: low-temp alarm waits its full 10 s
    suspend: [sim]                    # freeze the plant; drive the value directly
    given: { TempC: 45.0 }
    steps:
      - advance: 9.5s
        expect: { TempLowAlm: false } # the TON has not elapsed
      - advance: 1s
        expect: { TempLowAlm: true }  # ... and now it has
```

Runs are deterministic. The scheduler lands the clock exactly on each tick
rather than near it, so `dt` is exactly the configured period and a loop's
trajectory is identical on every run and every machine.

## A test file

```yaml
# heated-tank_test.yaml
tolerance: 0.5     # default ± for `near` in this file
suspend: []        # tasks frozen in every test in this file

tests:
  - name: pump seals in below the start level
    given:  { LevelPct: 35.0 }
    scans:  1
    expect: { PumpRun: true }
```

**The fixture is `nautilus.yaml`.** Tasks, scan rates, tag roles, seeds,
units, and descriptions all come from the manifest that deploys, so a test
never restates them and can never drift away from what actually runs.
Retune a gain in the manifest and the tests retune with it.

A test is:

| key | meaning |
| --- | --- |
| `name` | required; the identity in output and `-run` patterns |
| `given` | initial conditions, applied **before the first scan** |
| `suspend` | tasks that don't scan in this test (overrides the file default) |
| `tolerance` | default `near` tolerance for this test |
| `steps` | a list of steps — or omit it and write one step's keys inline |

A test with no `steps:` **is** one step, so simple cases stay short.

## Steps and time

| key | meaning |
| --- | --- |
| `given` | writes applied before this step's first scan |
| `scans: N` | run until the main task has completed N more scans |
| `advance: 12s` | run every due tick up to `now + 12s`, then land exactly there |
| `until: 45s` | run up to 45 s, stopping as soon as `expect` holds |
| `hold: 5s` | with `until`: how long the expectation must *stay* true |
| `expect` | checked at the end of the step (with `until`, at each tick) |
| `always` | checked after **every** scan in the step — invariants, not endpoints |
| `repeat: N` | run this step N times (see below) |
| `steps: [...]` | make this step a group of steps, which `repeat` repeats as a whole |

Exactly one of `scans` / `advance` / `until` per step. Omit all three to
assert on the seeded state before anything runs.

`scans` is the honest unit for combinational logic — a latch, a
comparison, a clamp — where "one scan" is the whole question. `advance` is
the unit for everything time-dependent.

`until` + `hold` is what a settling test actually needs. A loop that merely
passes through its target on the way to an overshoot has not settled, and
a bare "assert after 45 s" cannot tell the difference:

```yaml
  - name: PI settles a setpoint step and holds it
    steps:
      - until: 300s
        expect: { TempC: { near: 65.0 } }
      - given: { TempSP: 72.0 }
        until: 45s
        hold: 5s
        expect:
          - ABS(TempC - TempSP) < 0.5
        always:
          Heater: { between: [0.0, 100.0] }   # the clamp never breaks
```

### Repeating a step

A counter, a debounce or a pulse train needs the same stimulus N times.
`repeat: N` is allowed on any step, wherever a step is, and runs it N times.
To repeat several steps together, give a step `steps:` and put the repeat
on it: a group holds only `steps:` and `repeat:`, and groups nest.

```yaml
  - name: the 10th and 25th pulse
    steps:
      - repeat: 9                          # a group: nine pulses
        steps:
          - { given: { In: true },  scans: 1 }
          - { given: { In: false }, scans: 1 }
      - { given: { In: true }, scans: 1, expect: { Count: 10, Tenth: true } }
      - repeat: 5                          # a plain step, five times
        scans: 2
```

Every iteration runs fully, so an `expect:` or `always:` inside a repeat is
checked each time; the run stops at the first iteration that fails, and the
failure names it (`step 2.1 (line 41), repeat 7 of 24`: the step as written,
dotted inside groups, with the iteration). A step after a group keeps the
number it has in the file. `repeat` is 1 to 10000, and a test that expands
to more than 100000 steps is refused when the file loads, with the count.

## `given` — setting the world

`given` writes tags, routed by the **role the manifest already declared**:

- a `role: input` tag goes to the driver's input image, and arrives in the
  store at the top of the next scan, exactly as the field would deliver it;
- everything else is written straight to the tag store.

You don't restate which is which. That matters at commissioning: when a
tag moves from `role: state` to `role: input` because a real driver has
taken over from the simulation, no test changes.

Writing an undeclared tag is an error, not a new tag.

A dotted name may address one field of a UDT tag — `P101.Speed: 12.5` —
which zero-fills the rest of that struct the first time a test touches it.
Every dotted field named for the *same* tag in one `given` map composes
onto a single copy of that tag's current value and is written once, so
`{ P101.Running: true, P101.Speed: 12.5 }` sets both, regardless of key
order — a map's keys are otherwise unordered. A mapping for the whole tag,
`P101: { Running: true, Speed: 12.5 }`, is the same as naming each member:
the members it names are set and the rest keep their values. A member's
value converts by its declared type, exactly as a whole tag's does —
`P101.Hold: T#8h` on a `TIME` member, an enumeration member by name — in
`given:`, `force:` and `expect:` alike.

An array element is `[n]` from the array's declared lower bound —
`Recipe.Steps[2].Mode: Run` in `given:` and `expect:` alike. In a flow
mapping (`{ … }`) YAML reads `[` as a list, so quote an indexed key there:
`{ "Recipe.Steps[2].Mode": Run }`; a block mapping needs no quotes. A member
of an [enumeration](functions.md#enumerations) takes its name (or integer) at
any depth, the same as a whole enumerated tag, and a name that is no member
fails the test with the members listed.

A `TIME` tag takes an IEC literal or milliseconds, in `given:` and
`expect:` alike: `given: { HiLevelDelay: T#8h }`,
`expect: { HiLevelDelay: T#1h30m }`, or the same value as a number of
milliseconds (`30000` is `T#30s`). Write the literal when you can; it is
what the manifest's `init:` and the editors show.

**Tests never open a socket.** Whatever `driver:` says — including `eip` —
the test harness substitutes a stub, so a project bound to real hardware
is fully testable on a laptop with nothing on the network.

## Expectations

Per tag, either a value or a matcher:

| form | meaning |
| --- | --- |
| `PumpRun: true` | exact — BOOL, STRING, or a number; a `TIME` tag takes a `T#` literal or milliseconds |
| `{ near: 72.0, tol: 0.5 }` | within a tolerance (`tol` defaults to the file's `tolerance`) |
| `{ gt: }` `{ ge: }` `{ lt: }` `{ le: }` | numeric bounds |
| `{ between: [64.5, 65.5] }` | inclusive range |
| `{ eq: 0 }` | exact, spelled out |

Or an **ST expression**, compiled by the same compiler as the logic under
test — for anything a fixed matcher vocabulary can't say: expectations
computed from other tags, relationships between them, and reusable
predicates. Which one you wrote is unambiguous: a mapping is tag matchers,
a string is an expression, and a list may mix both.

```yaml
    expect:
      - PumpRun: true
      - ABS(TempC - TempSP) < 0.5        # relational — tracks the setpoint tag
      - NOT Overshot(TempC, TempSP, 2.0) # a FUNCTION from your library file
```

Reusable assertions are ordinary ST `FUNCTION`s returning `BOOL`, in the
project's library files — the same composition your logic already uses, so
they're callable from FBD and ladder too.

Program locals are addressable as `task.local` — `main.integral` — for the
retained state a program keeps but never publishes as a tag, the same way a
struct tag's field is: as a matcher, `main.integral: { gt: 0.0 }`, or bare
for exact equality, `main.integral: 3.0`. Name resolution is tag-first and
falls back task-local only when the head isn't a tag: an exact tag wins,
then `<tag>.<field>`, then `<task>.<local>`, then an error naming both
namespaces. `task.local` is this matcher-form address only — it is not
(yet) a name an **ST expression** string can reference; `main.integral` in
an expression like `main.integral < 5.0` fails to compile with `undeclared
identifier "main"`, because the generated `VAR_EXTERNAL` block an
expression compiles against only ever covers tags.

One assertion is implicit: **a scan that faults fails the test that ran
it**, with the error and the virtual timestamp. You never write that one.

## Alarms

Alarm state is **host state**: acknowledgement, shelf and the journal live
in the alarm engine, not in the tag store, and no ST expression can see
them. So they get a key of their own — `alarms:`, a sibling of `expect:`
rather than a matcher inside it, since `expect:` is a mapping of *tag* to
matcher and `expect: {alarms: …}` would be an assertion about a tag
literally named `alarms`.

The project needs an [`alarms:` section](/guides/alarms/) for any of this to
mean anything; without one, a test that uses these keys is an error rather
than a quiet pass.

| key | meaning |
| --- | --- |
| `active: [id, …]` | the exact set of ids active or unack-RTN, order-insensitive. `[]` asserts nothing is annunciating |
| `unacked: 2` | how many alarms are waiting on an operator |
| `shelved: [id, …]` | the exact set of shelved ids |
| `state: {id: unack-active}` | one alarm's ISA-18.2 state |
| `priority: {high: 1}` | active counts by priority |
| `journal: [active, ack, rtn]` | the exact sequence of event kinds this test produced, chronologically |

And three verbs, applied with `given:` before the step spends its time —
the same calls `POST /api/alarms/*` makes:

```yaml
- ack:      { ids: ["RTU9_ZONE15_FIT_001.HH"], by: test }   # or { all: true }
- shelve:   { id: RTU9_TNK01_LIT_001.L, for: 15m, by: test }
- unshelve: { id: RTU9_TNK01_LIT_001.L, by: test }
```

Virtual time comes free, and it is the reason this is worth having: the
engine reads the runtime's clock, so a five-minute `on-delay` is walked
exactly by `advance: 4m` then `advance: 1m1s`, and a fifteen-minute shelf
expires under `advance: 16m` — in microseconds, identically on every
machine.

```yaml
- given: { RTU9_ZONE15_FIT_001.PV: 120.0 }
  advance: 4m                    # the bit is set; the ALARM is not, yet
  expect: { RTU9_ZONE15_FIT_001.HH: true }
  alarms: { active: [], unacked: 0 }
- advance: 1m1s                  # ... and now the on-delay has elapsed
  alarms:
    active: ["RTU9_ZONE15_FIT_001.HH"]
    state: { RTU9_ZONE15_FIT_001.HH: unack-active }
```

`alarms:` is checked at the end of a step, so it does not combine with
`until:` — a step that waits and then asserts alarms is two steps, and
reads better as two. `examples/lift-station`'s and `examples/batch-skid`'s
`*_test.yaml` alarm ack/shelve checks are the whole thing working.

## Skipping a test

To switch a test off for a while, don't comment it out: the report never
mentions a commented-out test, so it gets forgotten. Give it a `skip:`
with the reason.

```yaml
tests:
  - name: tank fills to the high level
    skip: waiting for the new level sensor
    skip-until: 2027-01-31
    steps: ...
```

- The reason is required. An empty `skip:` is refused, and so is
  `skip-until:` with no `skip:` beside it.
- `skip:` at the top of the file skips every test in it; a test's own
  `skip:` replaces the file's.
- A skipped test does not run. The report counts it apart (`12 passed, 0
  failed, 2 skipped`) and lists it with its reason and `file:line`. In `-json`
  it is `"status":"skipped"` (with `"passed":false` and `skipReason`), and the
  editor's Test Explorer shows it skipped. It is never counted as passed,
  and a claim that cites a skipped test is not backed by it.
- `skip-until:` is the last day the skip holds (`2027-01-31`). After it the
  test runs again and fails if it still fails; the output says the skip
  expired, and `naut check` warns. (It is `skip-until`, not `until`,
  because a test's own `until:` is its settling time.)
- Skips do not fail the run. `naut test -fail-on-skip` exits non-zero if
  any test was skipped, for a CI that wants none; `naut test -no-skip`
  runs the skipped tests anyway.

## Freezing tasks

`suspend: [sim]` stops the named tasks from scanning for the duration of a
test. Freezing the task that simulates the plant is what turns a
closed-loop project into an open-loop test: drive the process value
directly and nothing fights you for it.

Everything declared runs by default. Naming what you freeze states the
intent — *this test drives the temperature, so the plant must not fight
it* — and it survives a fifth task being added to the project.

## Forcing — holding a tag against its writers

`suspend:` stops a whole task; a **force** holds one tag. `force:` in a
step puts tags in the controller's force table — the same one Force… in
the editor and `POST /api/forces` use — and they stay held, against the
driver's input image, the plant model and the logic alike, until an
`unforce:` names them (or `unforce: all`):

```yaml
- name: a forced level starts the pump while the plant keeps running
  steps:
    - force: { LevelPct: 20.0 }     # the sim task still scans; the force wins
      advance: 3s
      expect: { PumpRun: true }
    - force: { PumpRun: false }     # an output, against the logic
      advance: 2s
      expect: { PumpRun: false }
    - unforce: all                  # both return to their writers at once
      advance: 5s
      expect: "LevelPct > 20.0"
```

Where `given:` writes once and lets the next writer take the tag back,
a force is the lever for "hold this while everything else runs": a
sensor stuck at a value, an output held off while the sequence carries
on. Dotted member paths work as in `given:`. Forces end with the test.

## Reading a failure

A failure says what broke, when in virtual time, and what the process was
actually doing — with the units and descriptions from your manifest:

```
  FAIL  PI settles a 65 to 72 C step within 20 s
        heated-tank_test.yaml:9 — step 2 (line 7), t=3m50s
          ABS(TempC - TempSP) < 0.5   is false   (never held for 5s within 20s)

          TempC  °C  — Tank temperature
                 3m30s    3m35.7s    3m41.4s    3m47.1s      3m50s
               64.5001    66.1717     67.663    68.9935    69.6143
```

The location is the assertion that broke — the tag or expression inside
`expect:` / `always:`, or the `alarms:` key — so a terminal that links
`file:line` lands on it; the step it belongs to is named alongside, with
the step's own first line when that differs.

Values read the way the test writes them: a `TIME` shows as its literal
(`Delay = T#2m, want T#1m30s`), and so does a number asserted against one
(`{gt: 200000}` reads `want > T#3m20s`); an enumeration shows its member
name.

The trajectory is the point. Here the loop is fine and still converging —
the 20 s contract was too tight, which the numbers say and a bare
pass/fail wouldn't.

## In the editor

With the VS Code extension installed, a suite gets the treatment a program
gets.

The Test Explorer discovers every `*_test.yaml` in the workspace and runs
them individually, by file, or all at once. A failure shows inline on the
assertion that broke — `PumpRun = false, want true` — and the peek adds
the step, the virtual time and the trajectory.

Expectations written as ST are compiled as you type, against the tags your
project actually has — what `nautilus.yaml` declares, unioned with what
the programs bind, so a tag with no `init:` is typed by the program that
writes it. A name that doesn't exist is a squiggle before anything runs:

```
expect:
  - ABS(TempX - TempSP) < 0.5     undeclared identifier "TempX"
```

Hover a tag for what the manifest says it is — its unit, its description,
and what its role means in the scan. Completion offers the project's tags,
ST's builtin functions, and the `FUNCTION`s declared in your own library
files, which makes the reusable-predicate story discoverable rather than
something you have to remember.

All of that comes from the CLI's language server, so it needs `naut`
on your `PATH`. The rest of the file — keys, durations, matcher shapes —
is checked against a JSON schema, which needs the YAML extension
(`redhat.vscode-yaml`); the ST parts don't.

## In CI

The scaffolded workflow gates on all three:

```yaml
      - run: naut check .
      - run: naut test .
      - run: naut build -o my-plant
```

`naut test` exits non-zero on any failure (a skipped test is not one; see [Skipping a test](#skipping-a-test)). `-json` emits one
line-delimited event per test for editors and CI tooling (wrapped here for
reading):

```json
{"suite":"my-plant_test.yaml","name":"pump seals in below the start level and drops out above it",
 "line":19,"passed":false,"scans":3,"elapsedMs":300,
 "failure":{"step":3,"line":30,"stepLine":28,"atMs":300,
            "reason":"expectation failed","detail":"PumpRun = false, want true",
            "trace":[{"name":"PumpRun","desc":"Pump run command","atMs":[200,300],"values":["true","false"]}]}}
```

The event's `line` is the test's `- name:`. `failure.line` is the
assertion that broke (the tag key or expression inside `expect:` /
`always:`, or the `alarms:` key) and `failure.stepLine` is the first line
of the step it belongs to; a failure that belongs to no step — a scan that
faulted — has `step` and `line` 0.

Test files never reach a deployed controller: `naut build` excludes
`*_test.yaml` from the binary's embedded project. They gate the deploy;
they don't ride along on it.

## From a Go project

An SDK project runs the same suites through the same harness, so there is
one test story rather than two:

```go
func TestAcceptance(t *testing.T) {
    fsys := os.DirFS(".")
    proj, err := project.Load(fsys)
    if err != nil {
        t.Fatal(err)
    }
    acceptance.Run(t, fsys, proj.Runtime,
        acceptance.WithAlarms(proj.AlarmEngine))
}
```

`WithAlarms` is what makes the `alarms:` key work: it builds the
manifest's own alarm engine over each test's runtime, with an in-memory
journal and no notifiers — a test must never write to the site's alarm
database. Leave it off and everything else behaves exactly as before.

Hand-written Go tests get the virtual clock too — `acceptance.NewRuntime`
returns a runtime and a scheduler with `Advance`, `Scans`, `AdvanceUntil`,
and `Suspend`, for anything the YAML can't express.

## What these tests cannot do

**They can't prove the absence of a race between tasks.** The harness
replays one deterministic interleaving — every task once in `tasks:` order
at the start, as on a controller, then the next task due, ties broken by
declaration order — and that determinism is exactly what makes a test
reproducible. Real scheduling gives every task its own ticker and lets the
OS decide; a passing suite says your logic is correct under one valid
interleaving, not under all of them. That is a deliberate trade.

They also don't test the physics. A simulated plant is a fixture: it exists
so the control logic has something to control.

And they don't touch hardware. For driver conformance against a real
controller, see the EtherNet/IP guide's emulator.

## Against a Logix controller

A project with a `target: logix` section (experimental,
`docs/design/logix-authoring.md`) can run the same files against the
controller it was deployed to:

```sh
naut test                  # the program, on the nautilus runtime, virtual time
naut test --target logix   # the download, on the controller, real time
```

The second form writes tag values to a running controller (each input's
seed before every test, and every `given`), so from v0.24 it needs
`target.logix.writes: allowed` in the project's `nautilus.yaml`, as an
online edit does, and goes only to `target.logix.host` (with `slot` and
`port`). Without it the run is refused before the controller is browsed,
nothing sent, with exit status 4 (see [Writes to a running
controller](/guides/logix-authoring/#writes-to-a-running-controller)).

The second form browses the controller over EtherNet/IP and drives the
scenarios through it: `given` writes go to the controller and the step
waits until they read back; `advance: d` is `d` of wall time plus one
poll; `scans: n` is `n` task periods plus one poll (a continuous task has
no period, so it counts as one poll each); `until`, `hold` and `always`
are evaluated on every poll. A timing assertion is only as sharp as one
poll plus one scan, so give a timer's `near` that much tolerance.
`suspend` is a no-op — the tasks it names are nautilus tasks, none of
which runs on the controller — and the alarm verbs are not available.

Program-scope tags are served as `<Program>_<Tag>`; a scenario may use the
bare name and it is resolved.
