# lift-station — the flagship example

A duplex sewage lift station: the start-here project for `examples/`.
Generic water/wastewater pattern, deliberately small and fast-cycling —
no client names, tag conventions or logic. Gravity sewer flows into a wet
well (WW-101); two submersible pumps on VFDs, P-101 and P-102, lift the
wastewater into a force main. A level transmitter (LIT-101) and two float
switches (LSHH-101 high-high, LSLL-101 low-low) watch the well; a flow
meter (FIT-101) watches the discharge. The station alternates duty
between the two pumps every cycle (or holds the one the operator picks,
and never leads with a pump that can't take the call), brings the standby
pump in on a rising
level, and runs both on the high-high float regardless of anything else
in Auto.

```sh
naut check .                     # validate the bench build
naut check -m field.yaml .       # validate the field build
naut test .                      # the acceptance suite, virtual time
naut run .                       # dashboard + tag API on http://localhost:8080
naut build .                     # one deployable controller binary
```

`requirements.yaml` numbers what the station must do (R1 to R7). Each test in
`lift-station_test.yaml` starts its name with the IDs it checks, and `naut test`
ends with how many requirements the suite covers. See the requirements guide in
the docs site.

## Run it and see the HMI

1. `naut run .` in this folder, then open <http://localhost:8080>. This is
   the engineering dashboard: live tags and scan diagnostics. It needs no
   Node.
2. For the operator screen, build it once (needs Node.js 20+; steps are in
   [examples/README.md](../README.md#run-an-example-and-see-its-hmi)).
   Then `naut run .` again and open <http://localhost:8080>. The 2D P&ID is
   at `/`, and the dashboard moves to `/_nautilus/`.
3. For the 3D view, open <http://localhost:8080/3d> (or the 3D tab). Drag to
   orbit, click a pump or the wet well for its controls, and add
   `?look=paper` for the line-drawing look.
4. Make it do something: set `InflowGpm` to `950` in the dashboard and watch
   the lag pump join on both views.

**Needs naut >= 0.13.1.** `lib/` composition, a `FUNCTION_BLOCK`'s
declared initial values, and `naut compose` are on `main` but not in the
released v0.12.0 — build the CLI from source until 0.13.0 ships.

## What to open first

- `sequence.sfc` — the duty/standby state machine. Right-click →
  *Open With → SFC Diagram* to see the alternative divergence out of
  `Lead` (failover, lag, or post-run — priority by declaration order)
  and the simultaneous divergence into `(PostRun, Alternate)`.
- `level.fbd` — the level→speed PID and the high-level alarm seal-in.
  *Open With → FBD Diagram*.
- `permissives.ld` and `lib/motor.ld` — HOA, interlocks, the high-high
  override, and the `MotorStarter` ladder library block, instantiated
  once per pump. *Open With → Ladder Diagram*.
- `sim.st` / `lib/physics.st` — the bench-only plant: a wet-well level
  integrator and two pump/VFD models, in Structured Text.

## Tour the editor

Ten minutes against a running project — start `naut run .` in a terminal
and leave it running for all of this.

**Live values.** Open each of the four diagram files (`sequence.sfc`,
`level.fbd`, `permissives.ld`, `lib/motor.ld`) with *Open With → \<Diagram\>*
— every one shows live values on its pins/rungs/steps while `naut run .`
is up. Open `sim.st` as plain text (not a diagram — it has none) and the
same live values show as inline pills next to each variable.

**Set Live Value.** With `sim.st` open, find `InflowGpm`, run *nautilus:
Set Live Value*, and set it to `950`, the "storm" inflow the file's own
comment describes. Watch `P102_RunCmd` (or `sequence.sfc`'s diagram) go
true within a few minutes: the well fills past `LagOnLevel` and the lag
pump joins.

**The Testing view.** Open the Testing view and *Test: Run All Tests* —
`lift-station_test.yaml`'s whole suite, green, in well under a second of
wall time (it's virtual time underneath). Now open `tags/station.yaml`,
change `LeadOnLevel`'s `init: 60.0` to `70.0`, save, and run all tests
again: 10 of 20 turn red, starting with "R1.1 lead pump starts at LeadOn and
post-runs after LeadOff" — it drives the level to 65 %, which no longer
reaches the new 70 % call point. Click a failing test to see why it
failed. Revert the `70.0` back to `60.0`, save, and run once more —
green again.

**Download Program to Controller.** Open `lib/motor.ld` and change the
fail-to-run timer's preset — `t1`'s `PT := T#5S` — to `T#8S`. Notice the
toolbar's `≠ controller` pill (and the status bar's "nautilus: program
differs"): the workspace and the running controller have diverged.
`motor.ld` has no `PROGRAM` of its own (it's a library, instantiated by
`permissives.ld`), so running *nautilus: Download Program to Controller*
from here refuses — it names every program file in the project and asks
you to open one of them instead. Open `permissives.ld` (the program that
instantiates `MotorStarter`) and run *Download Program to Controller*
there instead: it composes `motor.ld`'s edit into `permissives.ld`'s
prelude, shows a confirmation naming what's about to ship, and the pill
clears once it's sent.

**Diff Ladder Diagram (vs Controller).** With `permissives.ld` still
active, run *nautilus: Diff Ladder Diagram (vs Controller)* — a diagram
overlay, not a text diff, showing exactly what changed between the
workspace and what the controller is running (nothing, right after a
download — edit the timer again to see it highlight the changed rung).

**Rollback.** Run *nautilus: Rollback Controller Program* (with
`permissives.ld` active — like Download, it resolves its target from the
active editor) to send the controller back to what it was running before
the download; the `≠ controller` pill returns to match.

**Diff … (vs git HEAD).** Make an edit and don't save it — e.g. rename a
step in `sequence.sfc`'s diagram — then run *nautilus: Diff SFC Diagram
(vs git HEAD)*: an overlay of the unsaved buffer against the last
committed revision, no controller involved.

**Diff Ladder Diagram (between git revisions…).** Commit a small change
to `permissives.ld`, make and commit another, then run *nautilus: Diff
Ladder Diagram (between git revisions…)*: two sequential quick-picks,
newest-first — type to filter down to the older side, then the newer —
and the diagram overlay shows what changed between exactly those two
commits, independent of both the working tree and the controller.

## What it demonstrates

| Feature | Where | Docs |
|---|---|---|
| SFC: alternative + simultaneous divergence, `N`/`S`/`R`/`P1`/`P0` qualifiers, a timer in an action body | `sequence.sfc` | [SFC](https://nautilus.joyautomation.com/languages/sfc/) |
| FBD: a `PID` closed loop, `SEL` chains, a hysteresis seal-in | `level.fbd` | [Function blocks](https://nautilus.joyautomation.com/languages/function-block/) |
| Ladder: interlocks, branches, a ladder-authored `FUNCTION_BLOCK` library called twice | `permissives.ld`, `lib/motor.ld` | [Ladder](https://nautilus.joyautomation.com/languages/ladder/) |
| ST: `TYPE`/`STRUCT` UDTs, a `VAR_IN_OUT` function block, plant physics | `lib/pump.st`, `lib/physics.st`, `sim.st` | [Structured Text](https://nautilus.joyautomation.com/languages/structured-text/) |
| Multiple tasks/scan rates, a project library in `lib/` | `nautilus.yaml` tasks: | [Function blocks, libraries, and tasks](https://nautilus.joyautomation.com/guides/blocks-and-tasks/) |
| Tag model: roles, units, descriptions, a UDT tag | `nautilus.yaml`/`field.yaml` tags: | [The tag model](https://nautilus.joyautomation.com/guides/tag-model/) |
| An I/O list: every field signal once, bound to Modbus TCP in the field and declared with bindings off on the bench; a writable single bit | `io.yaml`, `plant.yaml`, `io-list:` in both manifests | [The I/O list](https://nautilus.joyautomation.com/guides/io-list/) |
| Alarms: ISA-18.2 states, priorities, ack/shelve, explicit `defs:` | `alarms:` in both manifests | [Alarms](https://nautilus.joyautomation.com/guides/alarms/) |
| Retained state: setpoints and HOA modes survive a restart | `retain:` in both manifests | [Redundancy & retained state](https://nautilus.joyautomation.com/guides/redundancy/) |
| Online edits: warm-swap a running program from the editor | `server.online-edits` | [Online edits](https://nautilus.joyautomation.com/guides/online-edits/) |
| Acceptance tests: virtual time, `suspend:`, `advance:`/`until:`, alarm verbs | `lift-station_test.yaml` | [Testing](https://nautilus.joyautomation.com/reference/testing/) |
| HMI: a P&ID mimic (`*.mimic.json`), custom components + port sidecars | `lift-station.mimic.json`, `hmi/src/lib/*.component.json` | [HMI kit](https://nautilus.joyautomation.com/reference/hmi/) |
| HMI: the P&ID full-window, controls that pop out from the equipment, alarm banner/ack | `hmi/src/routes/+page.svelte`, `hmi/src/lib/EquipmentPanel.svelte` | [HMI kit](https://nautilus.joyautomation.com/reference/hmi/) |
| HMI: diagnostics (level trend, scan diagnostics, driver status) | `hmi/src/routes/diagnostics/` | [HMI kit](https://nautilus.joyautomation.com/reference/hmi/) |
| HMI: the same station in 3D — a `*.scene.json` over flat tags, six kinds as glTF data in files of their own | `lift-station.scene.json`, `hmi/src/lib/kinds/`, `hmi/models/build.py`, `hmi/src/routes/3d/` | [3D package](../../hmi-3d/README.md) |

## The control narrative

**Sequencing (`sequence.sfc`).** `PumpSequence` calls the lead pump
(`LeadReq`) once the level reaches `LeadOnLevel` (60 %), and calls the
standby in too (`LagReq`) if the level keeps climbing to `LagOnLevel`
(80 %) — both requests stay set until the level drops back through
`LagOffLevel` (55 %) then `LeadOffLevel` (30 %). Dropping below
`LeadOffLevel` doesn't stop the pump outright: it enters `PostRun`, a
fixed pump-down (`PostRunSec`) that finishes emptying the well before
the pump actually stops, running in parallel with `Alternate` — which
flips the duty pointer (`LeadIsP101`) so the *other* pump leads next
time, but only once `PostRun`'s timer has elapsed (a `P0`, not `P1`,
qualifier — see `docs/design/examples-dogfood.md` for why that distinction
matters). A lead pump that's commanded but never confirms running for
5 s (`FailToRun`, computed in the ladder) triggers an immediate
`Failover`: the standby takes the call this same scan, no waiting for a
post-run. So does a lead that stops being fit to lead mid-cycle
(`LeadUnavail`: switched out of Auto, or its permissive lost) while the
other pump is.

Who leads is `LeadSelect`: 0 alternates as above, 1 and 2 hold P-101 or
P-102. The `PickLead` action applies it while `Idle` and again as each
call starts, then makes sure the lead is fit: a pump is fit to lead
(`P101_DutyOk`/`P102_DutyOk`, in the ladder) when it is in Auto and
available, and an unfit lead hands the lead to the other pump if that
one is fit, whatever `LeadSelect` says. The selector is in the wet
well's panel on the HMI.

**Level and speed (`level.fbd`).** A single `PID` (`LIC-101`) turns wet-
well level into a speed reference (`SpeedRef`), targeting `LevelSP`
(45 %) and clamped to `[MinSpeedHz, MaxSpeedHz]`. It only runs closed-
loop while a pump is actually called (`AUTO := LeadReq`); otherwise it
free-wheels, bumpless, ready to resume. Each pump's own speed command
is zero when stopped, `SpeedRef` when running in Auto, and its own
hand speed (`P101_HandSpeedHz` / `P102_HandSpeedHz`) when running in
Hand — a small `SEL` chain, not a second PID. A second seal-in latches `HighLevelAlm` at `HighLevelAlmSP` (90 %)
with 5 % of hysteresis, so it doesn't chatter sitting on the setpoint.

**Permissives and HOA (`permissives.ld`, `lib/motor.ld`).** Duty mapping
turns `LeadReq`/`LagReq` into a request per physical pump
(`P101_Req`/`P102_Req`) via the `LeadIsP101` pointer, with the high-high
float (`LSHH101`) OR'd into both regardless of the sequence or HOA mode
— except HOA **Off** still wins, because `MotorStarter`'s own `run` rung
never asserts on `Mode = 0`. Each pump's permissive is the AND of no
seal fail, no over-temp, no VFD fault and no dry-run hold. The hold is
the low-low float latched: a trip sets `DryRunHold`, and it releases only
once the well is back at `LeadOffLevel` with the float clear, so a pump
(in Hand as much as Auto) doesn't run the well dry, stop, and restart the
moment the float lifts; `MotorStarter`
(`lib/motor.ld`, a ladder-authored `FUNCTION_BLOCK`, instantiated once per
pump) turns `(Mode, request, permissive, running-feedback)` into
`(Run, InHand, FailToRun, LockedOut)`, with its own 5 s fail-to-run timer
and a trip counter: three fail-to-run trips latch `LockedOut`, blocking
`Run` (and `Avail`) until the operator pulses `ResetFaults` — which only
clears the trip count once `LockedOut` has actually latched, so an
ordinary fail-and-retry in between doesn't quietly reset the tally (see
`docs/design/examples-dogfood.md`).

**Stats and totals (`stats.st`).** `RuntimeMeter` (`lib/pump.st`, a
`VAR_IN_OUT` `FUNCTION_BLOCK`) accumulates each pump's starts and run
hours into a retained `PumpStats` UDT tag, called once per pump. A
running station flow totalizer integrates `FIT101_Flow` into
`StationFlowGal`.

**The bench plant (`sim.st`, `lib/physics.st`).** `WetWellModel` integrates
the wet well's level from an inflow/outflow balance (small on purpose —
1,320 gal over the 13 ft span, so a full cycle takes minutes); `VfdModel`
(instantiated twice) turns a run command and speed command into a
running feedback, a ramping speed, and a current draw, with a bench-only
fault-injection input. Inflow is `InflowGpm` (190 gpm normally, a "storm"
is 950; at 640 the lead pump holds it alone) plus a slow sinusoid, so the level never sits dead flat.

## Bench vs. field

`nautilus.yaml` is the bench build: `driver: { type: memory }` plus the
`sim` task, so `naut run .` cycles the whole plant with nothing wired up.
`field.yaml` is the same control programs (`sequence.sfc`, `level.fbd`,
`permissives.ld`, `stats.st` — byte-identical) pointed at real VFDs and a
remote-I/O rack over Modbus TCP instead, with no `sim` task.

Both name the station's I/O list, `io.yaml`: 20 field signals, each on a
rack channel (`RIO.AI0`, `RIO.DI3`) or a VFD register, under the tag the
programs use (`LIT101_Level`, `LSHH101`, `P101_Running`). The field build
binds it (`io-list: io.yaml`), so each row's tag reads or writes its
channel or register. The bench names it with bindings off
(`io-list: { file: io.yaml, bind: false }`), so the same tags are declared
and the sim task writes them. `naut io render -m field.yaml` prints what
the list derives. `plant.yaml` names the three pieces the signals belong
to: the wet well and the two pumps.

`retain: { file: retain.json }` means a stray `retain.json` left over from
an earlier run changes the bench's (or field's) start state on the next
`naut run`/`naut test` — setpoints and HOA modes load from it, not from
the manifest's `init:` values, the moment it exists. `.gitignore` already
excludes it; delete it to get back to the manifest's declared start state.

## Run it on real VFDs

Two terminals — a `naut modbus serve` slave standing in for the VFDs and
the remote I/O, then the field manifest polling it:

```sh
# terminal 1: the list's bindings as one manifest, served with seed values
naut io render -m field.yaml -modbus all -o /tmp/lift-modbus.yaml
naut modbus serve --manifest /tmp/lift-modbus.yaml --values seed.json

# terminal 2
naut run -m field.yaml .
```

`io.yaml`'s modules give the real hosts (`endpoint:`); point them at the
slave (`127.0.0.1:5020`) to poll it, or leave them and it's the same
command against real drives.

`curl localhost:8080/api/state` shows the driver connected to all three
sources (`P101`, `P102`, `RIO`) and the seeded values on `LIT101_Level`,
`FIT101_Flow`, `LSHH101`, `LSLL101`, and the two pumps' seal-fail and
over-temp contacts, with no glue program between. A write — e.g. putting
`P101_Mode` to `1` (Hand) from the dashboard — reaches the slave: read
it back with `naut modbus browse -host 127.0.0.1 -port 5020 -unit 1
-table holding -from 2100 -count 2` and see the control-word bit and the
scaled speed register change.

The slave stood up by `naut modbus serve` doesn't emulate the drive — it
just holds whatever registers `seed.json` gives it, so writing `RunCmd`
doesn't make `Running` come back true on its own. `MotorStarter`'s own
fail-to-run timer (`motor.ld` → `lib/motor.ld`) doesn't know the
difference: if a pump is called (by the sequence, or Hand) and the slave's
`Running` bit hasn't gone true within 5 s, `FailToRun` latches, same as a
real stuck pump. Two ways to keep that 5 s window from tripping on a
bench: put P-101 in Hand and write its `Running` register back with
`naut modbus browse` before the timer elapses, or start it already true —
`seed.json` seeds `P101_Running: true` for exactly this, a static bench
where the point is exercising reads/writes, not a full run simulation.

## The operator screen

`hmi/` is a SvelteKit app built on the published
[`@joyautomation/nautilus-hmi`](https://www.npmjs.com/package/@joyautomation/nautilus-hmi)
kit (0.8.0). A bar across the top switches between three views and
carries the alarm banner, ack-all and the connection. The banner opens
the alarms panel (`hmi/src/lib/AlarmsPanel.svelte`) over any view: the
active alarms in the kit's `AlarmTable` (acknowledge, shelve, unshelve)
and the history in its `AlarmJournal`, read from the controller's alarm
journal.

**Chattering and floods.** The `alarms:` section turns live detection on
with its rates written out (`chatter: 3 in 60 s`, `flood: more than 6 in
10 min`). To see it, write `P101_FlapOverTemp` true (the Tags view or
`POST /api/tags`): the sim makes P-101's over-temperature contact 3 s and
breaks it 2 s, over and over, so after the controller's first minute the
alarm wears a "chattering ×N" badge. Click the badge to shelve it for 15
minutes with a reason (one line, required; it is written to the audit log
and the journal). Raise the inflow to a storm (`InflowGpm` 950) and
inject a few faults and a flood banner appears with the first alarms out
and the equipment behind them; Focus puts what needs a person first.
Tick "Chatter & floods" in the history to see the detection rows.

- **P&ID** (`/`): the wet-well mimic filling the window. Click a piece of
  equipment and its controls pop out on the right
  (`hmi/src/lib/EquipmentPanel.svelte`), with the station still live and
  clickable behind them. A pump gives its faceplate (HOA selector,
  running/speed/amps, starts/run-hours from `P101_Stats`/`P102_Stats`, the
  fault pills, Reset faults: `PumpFaceplate.svelte`); the wet well, a
  float or the sequence tag gives the level and its trend, the floats, the
  sequence, and the level setpoints with write-back
  (`WetWellPanel.svelte`); a check valve or the discharge gives what they
  show. Escape or × closes it.
- **3D** (`/3d`): the same station in 3D (below). Its equipment has the
  same ids, so a click opens the same controls.
- **Diagnostics** (`/diagnostics`): the level trend, scan diagnostics, and
  the field-driver status panel (honestly empty here: this project runs
  the loopback/Modbus drivers, not EtherNet/IP or Sparkplug).

It follows `examples/hmi-demo`'s pattern; that example's README is the
deeper reference for the mimic format, custom components, faceplates and
the dev proxy.

The screen consumes `@joyautomation/nautilus-hmi` and
`@joyautomation/nautilus-hmi-3d` from this checkout (`file:../../../hmi` and
`file:../../../hmi-3d`, as `examples/spatial-rig` does), so build both
packages once first:

```sh
cd ../../hmi && npm install && npm run package
cd ../hmi-3d && npm install && npm run package
cd ../examples/lift-station/hmi
npm install
npm run dev             # http://localhost:5173, proxying /api to :8080 —
                         # run `naut run .` in the project root first
```

To see it served by the controller itself (no proxy, one origin, exactly
how it ships):

```sh
cd hmi && npm run build      # -> hmi/build (adapter-static)
cd .. && naut run .           # server.hmi: hmi/build serves it at "/";
                               # the built-in dashboard moves to /_nautilus/
```

`server.hmi` tolerates the build directory being absent (`naut check`
and a fresh `naut run` before the first `npm run build` don't fail —
a request against a missing build just 404s), so both manifests set it
unconditionally.

### The mimic

`lift-station.mimic.json` lives at the **project root**, not under
`hmi/src/routes/` — the VS Code mimic editor discovers any `*.mimic.json`
anywhere in the workspace, and this way the SvelteKit app and the editor
share exactly one file (`+page.svelte` imports it three directories up).
That import crosses `hmi/`'s own project boundary, which Vite's dev
server refuses by default (files outside its root 403 the moment
anything tries to read/transform them) — `hmi/vite.config.ts` adds
`server.fs.allow` for the parent directory to fix it; see the dogfood log
for the friction. Open the file itself with **Open With → Mimic Editor**.

The wet well (`WW101`, a built-in `Tank`) is bound to `LIT101_Level`; two
float switches (`LSHH101`/`LSLL101`, both instances of the custom
`FloatSwitch` component below) sit at the high-high/low-low marks; P-101
and P-102 (both instances of the custom `SubmersiblePump` component) sit
submerged near the bottom, each with one `discharge` port on top; each
discharge line runs through a swing check valve (`CKV101`/`CKV102`, the
custom `CheckValve` component: mechanical, so no actuator, no position and
no tag; it draws in the same box as the kit's `Valve`) to a
`ToProcess`-style off-page connector labeled "FORCE MAIN".
Each pump's discharge runs carry `flowing` bound to `P101_Running` /
`P102_Running`; the two meet at a dotted tee and leave as one force main,
flowing on `FIT101_Flow`. The pumps' start and stop levels are the well's
`ranges` (the kit `Tank`'s): a bracket for the lead pump from on to off, and
one for the lag pump, each end bound to its setpoint tag, so moving one in
the wet well's panel moves its bracket. The high alarm and the speed loop's
level setpoint are `marks`; the high alarm is also a dotted line across the
well, grey until the level reaches it, and the water itself turns the alarm
colour while `HighLevelAlm` holds (the tank's `alarm`). The water is
otherwise a neutral grey: colour on this screen is for state and alarms.
Both floats hang at the well's left wall, clear of the pumps and risers.

The readings are the kit's bound labels, each with a sparkline of its
last five minutes (`<Mimic trends>`): LIT-101 right under the well's tag,
and FIT-101 on the force main after the tee, joined to it by a dashed
sense line (`at`). Above each pump, its state in words: Lead or Lag, its
speed, and its state as a status chip (`state`: Locked out, Fail to run,
VFD fault, Running, Stopped, the first that holds). Under the well, the
station's state: the wet well (High level, High-high, Low-low or Normal),
the sequence step in words (a STRING tag with `values`) and the lead-call
count.
The pumps say their state twice: the symbol lights up and its discharge
flows, and the chip says it in words.

### Custom components

Three components live in `hmi/src/lib/`, each with a
`{Name}.component.json` sidecar: its `ports`, so the extension's
**Nautilus: Edit Component Ports…** command (and the mimic editor's `p`
shortcut on a selected instance) has something to edit, and its
`preview.props`, the sample values the extension's **Open Component
Preview** pane renders the component with beside its `.svelte` (open
`SubmersiblePump.svelte` and press the preview button in the editor
title: a running pump at 48.5 Hz). The mimic editor's equipment palette
lists a custom component whether or not it has a sidecar — a sidecar is
still what gives an instance ports to wire a pipe to, so a ports-free drop
from the palette is a component with nothing to connect until one is
added:

- **`SubmersiblePump.svelte`** — `running`/`speedHz`-driven, one
  `discharge` port on top (`dir: "up"`). Because a custom component's
  ports live in its sidecar, which is an editor-time convenience that
  never ships with the built app, the mimic doc also carries the SAME
  port as an inline `ports` override on each `P101`/`P102` equipment
  entry — the same trick `examples/hmi-demo` uses for `HeatExchanger`.
  Skipping that (sidecar only, no inline override) is what a pipe with no
  visible run looks like in the built app: the discharge pipes silently
  collapse to a stub at the check valve with no line down to the pump —
  see the dogfood log.
- **`FloatSwitch.svelte`** — one component, two mimic instances
  (`LSHH101`/`LSLL101`), a `tripped` prop swinging the float's pivot arm.
  No pipe anchors it, so its sidecar's one port (`mount`) exists only so
  the extension has something to open — nothing binds to it.
- **`ToProcess.svelte`** (the force-main connector) — one `in` port on
  its left edge (`dir: "left"`), matching the same port the mimic doc
  already carries inline on the `TOPROC` equipment entry. Same idiom as
  `examples/hmi-demo`'s `Supply`/`ToProcess`.

`SeqStepTag.svelte` (the `SeqStep` readout in the wet well's panel) is
custom too, but ports-free and unanchored, so it has no sidecar.

### The 3D view

`/3d` is the same station in space: `lift-station.scene.json`, at the
project root beside the mimic, rendered by
[`@joyautomation/nautilus-hmi-3d`](../../hmi-3d) (the package
`examples/spatial-rig` is the test bed for). It places the equipment the
mimic draws — WW-101 cut open, the two floats on their cables, P-101 and
P-102 on the well floor, CKV-101 and CKV-102 on a valve pad, the force-main
connector — in metres, and binds the same tags: the water in the well is
`LIT101_Level`; each pump's body goes green, its lamp lights and its
impeller turns on `P101_Running` / `P101_SpeedHz`; each float swings up
on `LSHH101` / `LSLL101`; the discharge pipes flow on the pump's running
bit and the header on `FIT101_Flow`. The mimic's two readouts become
label text (`LIT-101 62.3 %` on the well, `195 gpm` on a flow meter
FIT-101 on the header); the sequence step is in the wet well's panel and
the alarm banner in the bar above. Orbit with the mouse,
and click equipment for its controls: the page turns off the view's own
read-only inspector (`inspector={false}`) and opens the P&ID's
`EquipmentPanel` for the picked id. `?perf` adds the frame rate and
latency.
The HUD's look button cycles `lit` (the models in their own paint),
`flat` (the same models matte) and `paper` (the station as a line
drawing, design §3f — the look `examples/well-site` opens in); `?look=paper`
starts there. Keeping the P&ID and the 3D view of one station side by
side is the point: each is a check on the other.

Two things about the file are worth reading:

- **Flat tags, no struct.** The rig binds one struct tag per node and
  reads members off it (`P101.Running`); this project's tags are flat
  (`P101_Running`), so every node here has no `tag` and a `bind` map
  instead — the mimic's own grammar, `"bind": { "running": "P101_Running",
  "speedHz": "P101_SpeedHz" }`, supplying each member the kind reads, in
  the label's status text as well as the geometry. `naut check .` holds
  every ref to the manifest's tags. One thing the struct-tag form gives
  that this cannot yet: alarm halos follow a node's `tag`, so here the
  alarms are in the HUD banner, not on the equipment.
- **Six kinds as data, each in a file of its own.** The package's
  built-ins are a tank, a pump and a valve; a lift station has a wet well,
  submersible pumps, float switches, check valves, a flow meter and a
  force main leaving the drawing. Each is a `hmi/src/lib/kinds/*.kind.json`
  the scene names by path (`"wet-well": "hmi/src/lib/kinds/wet-well.kind.json"`):
  a glTF under `hmi/static/models/` and a `drive` list naming the meshes
  live values move (`Fluid` scales with level, `Motor` and `Volute` tint
  while running, `FloatUp` / `FloatDown` show by the switch, `Display`
  lights with flow), plus a `status` template for the label — no Svelte
  names a pump. The 3D page globs the files into `modules` for the view,
  the way it would component files; `naut check` reads them next to the
  scene; in VS Code each opens in the **kind editor** — the model on a
  turntable, its mesh names for the drives, sample values for the label. `hmi/models/build.py` generates the six
  models with Blender (`blender -b -P hmi/models/build.py`), the same
  recipe as the package's own `models/build.py`, so a mesh name or a
  dimension is a line to change and a file to regenerate.

In VS Code the scene opens in the **scene editor** (a palette of these
kinds, a gizmo, the looks) and each kind file in the kind editor; the
positions in the file were first set by hand against the running process
and have been nudged there since.
