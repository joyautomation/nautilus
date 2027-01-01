---
title: Operator screens
description: A *.mimic.json is an operator screen as data — equipment placed on a canvas, pipes between it, tags bound to it — that the VS Code extension edits graphically and runs live, with buttons that command the plant.
---

An operator screen in nautilus is a file: `*.mimic.json`, anywhere in the
project. (A *mimic* is a process diagram: the pump, tank and pipes drawn as
the plant is laid out.) It places equipment on a canvas, runs pipes between it, and binds
each piece to the tags it shows. The VS Code extension opens it in a
graphical editor, and with a controller running (`naut run`, or the
playground) the screen animates with the process and its controls write to
the controller. The JSON stays the file you commit, review and diff, the
same as a program.

The same document renders in a SvelteKit HMI through the
[`@joyautomation/nautilus-hmi`](https://www.npmjs.com/package/@joyautomation/nautilus-hmi)
`<Mimic>` component, for the spatial part of a larger app.

## The document

```json
{
  "name": "Filter gallery",
  "canvas": { "width": 1200, "height": 700 },
  "equipment": [
    { "id": "T1", "component": "Tank", "x": 80, "y": 120, "width": 160, "label": "TK-101",
      "bind": { "levelPct": "TK101_Level" } },
    { "id": "P1", "component": "Pump", "x": 300, "y": 360, "label": "P-101",
      "bind": { "running": "P101_Running" } },
    { "id": "Start", "component": "CommandButton", "x": 300, "y": 460,
      "props": { "tag": "P101_StartPB", "label": "Start" } }
  ],
  "pipes": [
    { "id": "suction", "from": { "equip": "T1", "port": "bottom" }, "to": { "equip": "P1", "port": "in" },
      "points": [], "routing": "orthogonal", "bind": { "flowing": "P101_Running" } }
  ],
  "labels": [
    { "text": "TK-101", "x": 80, "y": 300, "bind": "TK101_Level", "unit": "%", "decimals": 1 }
  ]
}
```

- **`canvas`** is the logical size; the screen scales it to fit.
- **`equipment`**: each item names a `component` and its top-left `x`, `y`
  in canvas units, with an optional `width` and `height`, a `label`, static
  `props`, and `bind`, which maps a component prop to a tag name. A leading
  `!` negates a BOOL tag (`"stopped": "!P101_Running"`). `behind: true`
  draws it under the pipes (a wet well with pumps inside it).
- **`pipes`**: a polyline of `points`, or anchored at either end to an
  equipment's named port (`from`, `to`); `routing: "orthogonal"` draws
  right angles, and `routing: "auto"` routes the line for you. Bind
  `flowing` (and `rate`) to animate the flow.
- **`labels`**: static text, or with `bind` a live readout. naut's own
  pages draw a readout with a trend of its last few minutes after the
  number (`<Mimic trends>` in an app); `"trend": false` leaves it off,
  `"min"` and `"max"` fix its scale. A STRING tag (a sequence's step)
  shows as it is; `values` gives words for the values it takes
  (`{"PostRun": "Post-run delay", "0": "Out of service"}`), a step's name
  or a state code. A BOOL shows TRUE or FALSE; its words take the
  lowercase keys `"true"` and `"false"`
  (`{"true": "Online", "false": "Offline"}`). A reading sits by what it measures: on its line
  or vessel, or just under the equipment's name. `"at": [x, y]` is the
  point the reading belongs to: a dashed sense line joins the label to
  it, for a reading that can't sit by what it measures. With `state` instead of `bind`, the label
  shows a state in words as a status chip: the first whose `when` tag is
  true, else the one with no `when`, which comes last:
  `"state": [{"when": "P101_Fault", "text": "Fault", "kind": "critical"},
  {"when": "P101_Running", "text": "Running", "kind": "good"}, {"text":
  "Stopped"}]` (`kind`: `off`, the default, `good`, `warning`, `serious`,
  `critical`). Equipment an operator watches run says its state this way
  beside its symbol, as well as on it. `"as"` picks how a label is drawn:
  `chip` (the default), `text` (bare text outlined in the background
  colour, legible over a liquid or a pipe) or `row` (the `ReadoutRow`: a
  name cell, then the value, its trend and its state, so a row can carry
  both `bind` and `state`). Rows stacked under a vessel take one `width`
  and line up as a table. `"align": "center"` makes `x` the label's middle:
  a pump's On/Off, speed and Lead/Lag stack over it as `text`, centred.
  Name things as an operator says them (Pump 1, Level, High Switch); tag
  numbers go in the panel a click opens.
- **`panel`** on a piece of equipment: what a click on it opens (see
  [Panels](#panels-what-a-click-opens)).
- **`description`**: a line on what the screen shows; naut's bar puts the
  first screen's beside the project's name.
- **`look`**: `isa101` (the default: flat grey, colour only for a state or
  an abnormal condition) or `realistic`.

## Built-in equipment

| Component | Props to bind | Ports |
|---|---|---|
| `Tank` | `levelPct` (`shape`: `vessel`, `open` or `pit`; `hatchAt`: where a pit's access hatch sits across its slab, 0 to 1; `marks`: the levels that matter, `[{"label": "Lead on", "tag": "LeadOnSP"}, {"label": "High alarm", "value": 90, "alarm": true}]`, an arrow and its value at each on the vessel's left, or past its scale with `marksSide: "right"`; an `alarm` mark, `true`, `"high"` or `"low"`, is also a dotted line across the vessel and stays grey with a hollow arrow until the level reaches it; `ranges`: a pump's start and stop as one bracket beside the scale (right-hand marks stand beyond them), `[{"label": "Lead", "on": "LeadOnSP", "off": 30}]`, a number in % or a tag at each end, overlapping ranges in columns of their own; `alarm`: a condition that turns the liquid, otherwise a neutral grey, the alarm colour while it holds; `highHigh`, `high`, `low`, `lowLow`: alarm levels in % to bind, each an alarm mark HH, H, L or LL, all replaced by `marks` when that is given) | `top`, `left`, `right`, `bottom` |
| `Pump` | `running`, `speedPct`, `fault` | `in`, `out` |
| `Valve` | `openPct`, `fault` | `in`, `out` |
| `Motor` | `running`, `speedPct`, `fault` | |
| `Conveyor` | `running`, `fault`; set in `props`: `dir` (the way the belt carries: `right` or `left`) | `in`, `out` |
| `Loop` | `pv`, `sp`, `outPct`, `mode` (0 manual, 1 auto, 2 cascade), `fault`: a loop's instrument bubble | |
| `Heater` | `powerPct` | |
| `Gauge` | `value`, `setpoint` | |
| `Sparkline` | `values` | |
| `CommandButton` | `held`, `disabled`, `disabledReason`; set in `props`: `tag` (the tag it writes), `label`, `kind` (`start`, `stop` or `neutral`: green, red, plain) and `pulseMs` | |
| `WriteToggle` | `value`; the tag it writes is the `tag` prop | |
| `SetpointGroup` | `title`, `items` (`[{"tag": "Kp", "label": "Gain", "unit": "", "decimals": 2}]`), `columns`; an item takes `scale` (the field shows the tag divided by it and writes what you type times it: `1000` shows a TIME in seconds), and `min` and `max` (a typed value outside them is refused and not written): it reads and writes the items' tags itself; give it a width, never a height | |
| `OffPage` | `label` (where the line goes on another screen: `TO FILTER GALLERY`), `dir` (the way it points: `right`, `left`, `up`, `down`) | `top`, `left`, `right`, `bottom` |

## Equipment from a template

*New in v0.25: v0.24 and earlier releases have no `naut equipment add`.*

```
naut equipment add Pump
```

puts a working pump, P101, into the project: its data type and control block
(`lib/Pump.st`: hand or auto, start and stop, fail to run), an asset type with
its page and its fault alarm, a bench simulator and an acceptance test. It
writes the pump's tag, tasks and plant row into `nautilus.yaml` and
`plant.yaml`, leaving what was there as it was, and replaces no file. Run it
again for P102, or name one with `--id`.

`naut test` starts and trips the pump and expects the alarm. The copies are
yours: change them. When a real pump is wired, take its simulator task out of
`nautilus.yaml`.

An asset type's `alarms:` names BOOL members that alarm on every equipment of
the type:

```yaml
alarms:
  - { member: Fault, name: "{tag} pump fault", priority: high }
```

The project needs an `alarms:` section for them to be raised; `naut check`
warns when it has none. An alarm the manifest or the device wiring declares on
the same member wins.

```
naut equipment add Valve
```

puts an on/off valve, XV101, into the project: spring closed, with a limit
switch at each end. It opens and closes in hand or auto, and faults when it
does not reach its limit within `TravelTime`, `T#10s` unless you say otherwise.
A motor-driven valve takes longer; set its own time on its tag in
`nautilus.yaml`:

```yaml
- { name: XV101, role: state, type: Valve, init: { TravelTime: T#90s } }
```

The valve's page and panel show the travel time in seconds, and an operator
allowed to write it can change it there (`init:` still sets what it starts
with, and a change made on screen is lost at a restart unless the tag is
retained).

```
naut equipment add Motor
```

puts a motor on a variable-speed drive, M101, into the project. It starts and
stops in hand or auto, sends the drive the speed `SpeedSpPct` asks for, and
faults on a drive trip or when it does not report running within `StartTime`,
`T#5s` unless you say otherwise. A soft start or a long ramp takes longer;
set its own time on its tag in `nautilus.yaml`:

```yaml
- { name: M101, role: state, type: Motor, init: { StartTime: T#30s } }
```

The motor's page and panel show and change the start time the same way, with
either kind of motor. Neither screen takes less than 0.5 s or more than
600 s. The peristaltic, VFD and PD pumps' screens do the same with their start
time. The time is also how long run feedback may be lost while running before
the fault, so raising it delays that trip too. For a slower valve, motor or
pump, raise `max` on the setpoint in its `asset-types/` file. The conveyor's
screen shows its start time but does not change it: it is also how long the belt
may stall.

A project that added its equipment with an earlier nautilus keeps its
`asset-types/` files: add the rows there to get them. An app's own HMI also
needs a kit (`@joyautomation/nautilus-hmi`) that knows `scale`, or it shows
and writes milliseconds.

```
naut equipment add Motor --kind dol
```

puts in a motor started direct on line by a contactor instead: the next free
M id, of the type `DOLMotor`, with no speed. It starts, stops, trips and fails
to run as the drive's motor does, and takes the `types: Motor` style values.

```
naut equipment add Pump --kind peristaltic
```

puts in a peristaltic (tube) pump on a variable-speed drive: the next free P id,
of the type `PeristalticPump`, with its own symbol. It takes the `types: Pump`
style values. On top of the pump's start, stop and fail to run it has:

- a speed setpoint and feedback, as the drive's motor does;
- a flow in L/h **calculated** from the speed, `MaxRpm` and `MlPerRev` (set
  them with `init:` on the tag). It is not measured: a worn or burst tube makes
  it wrong;
- a leak trip from a leak detector, held until Reset with the head dry (the
  hold is not kept across a restart);
- a count of the tube's turns, `P101_TubeRevs`, and a low alarm once it passes
  `TubeLifeRevs`. That never stops the pump. "Tube changed" zeroes the count
  while the pump is stopped.

A tube pump may run dry, so there is no dry-run trip. This is general
engineering practice, not taken from a datasheet: check it against your pump's.

The turns are kept across a restart where `nautilus.yaml` has a `retain:`
section when the pump is added. Without one they reset on restart until you add
`retain: {}` and `retain: true` on the `P101_TubeRevs` tag. The section also
keeps every setpoint and online edit across restarts. The pump's own tag is
not retained: it comes back stopped.

```
naut equipment add Pump --kind vfd
```

puts in a centrifugal pump on a variable-speed drive: the next free P id, of the
type `VFDPump`, drawn with the `Pump` symbol. Beside the pump's start, stop and
fail to run it has a speed setpoint and feedback, a minimum speed
(`MinSpeedPct`, 30 %), and two trips that hold until Reset:

- **low flow:** `Flow` under `MinFlow` for `LowFlowTime` (10 s) while running;
- **high pressure:** `Pressure` over `MaxPressure` for 2 s while running.

Low-flow and high-pressure trips are off until MinFlow / MaxPressure are set, so
this pump has no dry-run protection yet. Set them with `init:` on the tag.
`Flow` and `Pressure` come from your instruments, in your units. This is general
engineering practice, not taken from a datasheet: check it against your pump's.

To control the flow (or the pressure) with the pump, `naut equipment add Loop`,
then give it the measurement and give the pump its output, in a program of your
own:

```iecst
PROGRAM P101_Flow
  FIC101.Raw := P101.Flow;
  IF P101.Auto THEN            (* in hand the operator sets the speed *)
    P101.SpeedSpPct := FIC101.OutPct;
  END_IF;
END_PROGRAM
```

On the loop's tag, set `RawLo` and `PvLo` to the bottom of the flow's range and
`RawHi` and `PvHi` to the top, with `init:`. Add the program to `tasks:` and take
the `FIC101_sim` task out, or the loop goes on controlling its own simulated
process. Then tune the loop, and change or remove `p101_test.yaml`: it expects
the pump to stand alone, and the loop's alarms now show beside the pump's.

```
naut equipment add Pump --kind grinder
```

puts in a grinder pump on a reversing contactor starter: the next free P id, of
the type `GrinderPump`, drawn with the pump's symbol. **After a jam it reverses
and restarts by itself up to 3 times.** A jam is current above `JamAmps` for
`JamTime` (`T#2s`), not looked for during `StartDelay` (`T#5s`) after a forward
start. The pump stops, waits `DeadTime` (`T#2s`), reverses for `ReverseTime`
(`T#5s`), waits again and runs forward. A jam after `MaxRetries` (3) reversals
latches `JamTrip` until Reset. `ClearTime` (`T#1m`) of clean running forgets the
reversals.

- **There is no jam protection until `JamAmps` is set.** It is 0, off, as added.
  Set it for each pump with `init:` on its tag.
- Wire `P101.RevCmd` to the reverse contactor. The block never has it on with
  `RunCmd`, but interlock the two contactors in the starter as well.
- A stop or a fault during the retries ends them. After that, and after a jam
  trip, auto is held off (`Held`): it starts again once `AutoRun` has dropped, or
  from hand. Reset alone does not start it.
- Stop is a hand button, as with the other pumps, except that in auto it also
  acts from a jam until `ClearTime` of clean running has forgotten it.
- A restart of the controller forgets `JamTrip`, `Held` and the retries: in
  auto the pump starts again if `AutoRun` is on.
- Reversing is not watched for a jam.

```yaml
- { name: P101, role: state, type: GrinderPump, init: { JamAmps: 18.0 } }
```

The count of jams, `P101_JamCount`, is kept across a restart where
`nautilus.yaml` has a `retain:` section, as the peristaltic pump's turns are.
The pump's own tag is not: it comes back stopped. This is general engineering
practice, not taken from a datasheet: check it against your pump's.

```
naut equipment add Pump --kind pd
```

puts in a positive displacement pump (rotary lobe, progressive cavity, gear) on
a variable-speed drive: the next free P id, of the type `PDPump`, drawn with the
pump's symbol.

**Fit a relief valve.** Against a shut valve this pump's pressure rises faster
than a drive can stop it: the trip below is not the protection.

- A high-pressure trip: `Pressure` above `MaxPressure` for `PressTripTime`
  (`T#500ms`) stops it and latches. Reset is refused while the pressure is
  still above the limit.
- A dry-run trip: `Flow` below `MinFlow` for `LowFlowTime` (`T#10s`) while
  running.
- **Both are off, 0, as added.** Set them with `init:` on the tag.
- The speed command is held between `MinSpeedPct` (0) and `MaxSpeedPct` (100).
- After any fault nothing starts by itself. In auto it is held off (`Held`)
  until `AutoRun` has dropped, or you select hand.
- A restart of the controller forgets the trips and `Held`, and the pump's tag
  is not retained: in auto it starts again if `AutoRun` is on.

```yaml
- { name: P101, role: state, type: PDPump, init: { MaxPressure: 6.0, MinFlow: 5.0 } }
```

This is general engineering practice, not taken from a datasheet: check it
against your pump's.

The pumps and both motors added this way run on one shared block,
`lib/EquipmentStartStop.st`. It is the project's copy: a change there changes
all of them. A `lib/Pump.st` or `lib/Motor.st` that an earlier naut added is
kept as it is, with its own start and stop logic.

```
naut equipment add Tank
```

puts a storage tank, TK101, into the project. Its level transmitter's signal
`LTRaw` (4 to 20 mA) is scaled to `LTPct`, and to `LTLevel` in your units
(0 to 5 m), and it alarms at high-high, high, low and low-low (90, 80, 20 and
10 %, clearing 2 % back). The limits are setpoints on its page. Set a tank's
own signal and range on its tag in `nautilus.yaml`:

```yaml
- { name: TK101, role: state, type: Tank, init: { EuMax: 3.2 } }
```

```
naut equipment add Conveyor
```

puts a belt conveyor, CV101, into the project. It starts and stops in hand or
auto, and faults when its zero-speed switch (`Moving`) does not see the belt
move within `StartTime` (at a start or after a stall), 5 seconds unless you say otherwise; set its own time
on its tag with `init: { StartTime: T#30s }`. A pull cord (`CordOk`) or a belt
alignment switch (`AlignOk`) trips it, and it stays stopped, in auto too, until
Reset is pressed with the switch healthy again. Both start TRUE, so wire them
before you rely on them. This is no substitute for wiring the pull cord into
the starter's control circuit.

```
naut equipment add Loop
```

puts one analog control loop into the project, FIC101: a transmitter scaled to
your units, the `PID` block, manual, auto and cascade, high, low and deviation
alarms with a deadband, and a simulated process. FIC is a flow loop; `--id`
picks the measured variable, `--id LIC101` for level, `PIC101` for pressure,
`TIC101` for temperature.

`Mode` is 0 manual, 1 auto, 2 cascade. Changing between manual and auto does not
move the output: in auto the manual output follows the real one, and going to
auto the PID starts from the manual output. In cascade the setpoint is
`CascadeSp`, which the controller above writes, and leaving cascade keeps it.
Out of cascade `CascadeSp` follows the setpoint, so entering cascade moves
nothing until that controller writes. A change of `Gain` or `Ti` does not move
the output either.
The integral time `Ti` must be above `T#0s` for the change to auto to be
bumpless. Set the range (`PvLo`, `PvHi`, `RawLo`, `RawHi`), the tuning (`Gain`,
`Ti`, `Td`, `Direct`) and the limits on the tag:

```yaml
- { name: FIC101, role: state, type: Loop, init: { PvHi: 500.0, Ti: T#30s, HiLimit: 450.0 } }
```

The asset type's `loop:` names the tags its faceplate draws; the value, the
setpoint and the limits are in your units. The faceplate's range follows each
loop's `PvLo` and `PvHi`; the unit it shows is the asset type's, in
`asset-types/Loop.asset.yaml`. A panel you write by hand takes the same key:

```json
"panel": { "loop": { "pv": "FIC101.Pv", "sp": "FIC101.Sp", "out": "FIC101.OutPct",
  "manual": "FIC101.ManPct", "mode": "FIC101.Mode", "unit": "gpm",
  "lo": "FIC101.PvLo", "hi": "FIC101.PvHi",
  "outLo": "FIC101.OutMin", "outHi": "FIC101.OutMax" } }
```

Naming the limits turns the guard on: the faceplate then refuses a typed
setpoint outside `lo` and `hi`, and a typed manual output outside `outLo` and
`outHi` (read as the PID reads them: both 0 is 0 to 100). Without the names, or
while their tags can't be read, the value is written as typed, though the bars
still draw 0 to 100. The output needs both names.

The Siemens and Logix targets both take
the loop.

## Pipes and ports

A pipe is a polyline in canvas units, the same units as `x` and `y`:

```json
{ "id": "header", "points": [[300, 820], [1500, 820]],
  "bind": { "flowing": "P501_Running" }, "color": "#3e6f96" }
```

Anchor an end to a piece of equipment instead with `from` or `to`,
`{ "equip": "<id>", "port": "<port name>" }`. The end then follows the
equipment wherever it moves, and `points` holds only the bends in between
(it may be empty: `[]`). `routing: "orthogonal"` turns each pair of points
into a right-angled L; without it the segments are straight.

With `routing: "auto"` the screen routes the pipe itself: give it its two
ends and no points, and it draws the line square, clear of every piece of
equipment and every label, with as few bends and crossings as it can, and
never along another pipe. An end can also be another pipe, which it tees
into wherever is best, so a drop runs to its header without you working
out where:

```json
{ "id": "AIR_HDR", "routing": "auto",
  "from": { "equip": "AIR_IN", "port": "right" }, "to": { "equip": "AIR_END", "port": "left" } },
{ "id": "F1_AIR", "routing": "auto",
  "from": { "equip": "XV104", "port": "top" }, "to": { "pipe": "AIR_HDR" } }
```

Points on a routed pipe are waypoints it passes through, to steer a line.
Once routed, it is drawn like any other pipe: a drop routed to its header
ends on the header's line and gets the tee's dot, and a crossing is broken
as below. A routed pipe the screen can't get through draws straight
across, and `naut check` says which.

- **`flowing`** (a BOOL, or a number above zero) animates the flow in the
  direction the points run, so draw a pipe from where the water comes from.
- **`rate`** sets how fast, as a fraction of full flow, 0 to 1. Bind it to
  a tag that holds that fraction (a flow over its design flow, computed in
  the program), not to the flow in engineering units.
- **`color`** is the pipe's flow colour; the wall stays the screen's grey.

Pipes join where one ends on another: a branch whose end sits on a
header's line is a tee, drawn as one run. Where two pipes cross without
either ending there, the screen draws the crossing as a P&ID does: the
flatter pipe (the header) passes over, unbroken, and the other is broken
either side of it. Where a pipe ends on another, the screen draws a dot,
as a schematic marks a connection. So a drop that should join the third
header down ends on that header's line (and gets its dot there), and
crosses the two above it.

A label on a line breaks the line under its text, as a line label does on
a P&ID, so a header's name can sit on the header.

A port is a named point on an equipment's box, as fractions of it: `x: 0,
y: 0.5` is the middle of the left edge. The built-ins have the ports in the
table above. A component of your own has none until its
`{Name}.component.json` gives it some (below).

## Controls that write

A screen is for operating the plant, not only watching it. `CommandButton`
is a momentary pushbutton: pressed, it writes `true` to its `tag`, then
`false` 400 ms later (`pulseMs`; `0` latches `true` for a command bit the
program clears itself). `WriteToggle` is a lamp and a switch for a BOOL
tag: it shows `value` and writes the opposite when pressed.

```json
{ "id": "BW2", "component": "CommandButton", "x": 40, "y": 600,
  "props": { "tag": "F2_BackwashReq", "label": "Backwash F-2", "pulseMs": 0 },
  "bind": { "held": "F2_BackwashReq" } }
```

The write is the same one Toggle Bit and **Set Live Value…** make: a POST
to the controller's [tag API](/guides/http-api/). It goes while live values are
on and a controller is running; otherwise, and when the controller refuses
it (a forced tag, say), the control shows why beside itself. In the editor,
a click on a control operates it while a controller is connected; with
live values off, the whole piece is the editor's to select and drag again.

## Panels: what a click opens

The drawing shows the plant's state and values; an operator changes them
in a panel. A piece of equipment's `panel` lists its live readings, its
setpoints, its commands and its switches, and a click on it opens them in
a panel beside the drawing, which moves over to make room. The plant
keeps running behind it, and × or Escape closes it.

```json
{ "id": "P501", "component": "Pump", "x": 900, "y": 640,
  "bind": { "running": "P501_Running" },
  "panel": {
    "title": "P-501 backwash pump",
    "readings": [
      { "tag": "P501_Running", "label": "State", "on": "Running", "off": "Stopped" },
      { "tag": "FIT501_Flow", "label": "Flow", "unit": "gpm", "decimals": 0 }
    ],
    "setpoints": [{ "tag": "BW_FlowSP", "label": "Backwash flow", "unit": "gpm", "decimals": 0 }],
    "commands": [
      { "tag": "P501_Start", "label": "Start", "kind": "start" },
      { "tag": "P501_Stop", "label": "Stop", "kind": "stop" }
    ],
    "toggles": [{ "tag": "P501_OOS", "label": "Out of service" }],
    "links": ["FIT501"]
  } }
```

- **`readings`**: a number shows with its `unit` and a trend of its last
  few minutes (`min`, `max` fix the trend's scale); a true/false shows the
  words `on` and `off` give, as an alarm with `"alarm": true`.
- **`setpoints`**: fields that write their tags, as `SetpointGroup`'s items.
- **`commands`**: momentary buttons, as `CommandButton` (`held` names the
  tag that reads back as pressed).
- **`toggles`**: switches that hold a bit on or off, as `WriteToggle`.
- **`links`**: other equipment whose panels this one opens.
- A string opens another's panel: `"panel": "P501"` on the pump's flow
  meter.

Equipment with no panel isn't clickable, and a click on it reaches what's
under it, except on its own controls. `naut check` checks every tag a
panel reads or writes and every id it names. In an app,
`<EquipmentPanel {doc} {tags} {quality} {write} bind:selected />` beside
`<Mimic ... onequipmentclick={(eq) => (selected = eq.id)} clickable={(eq) => !!panelFor(doc, eq.id)} {selected} />`
does the same. With `quality={rt.frame?.quality}`, a reading, setpoint, switch or
command whose tag is not Good is badged (`STALE`, `BAD`, `SUBST`); the
controls can still be used.

## Your own components

Any `*.svelte` component in the project can be placed by name, next to the
built-ins: the editor finds it, compiles it and renders it on the canvas.
This is how a screen gets what the built-ins don't draw: a filter cell in
section, a valve with its limit switches, a whole gallery.

It is an ordinary Svelte 5 component: its props are what `props` and
`bind` set, plus these, which every piece of equipment is given:

- `width`, `height` and `label`, from the document. The equipment's box is
  that size, so a component that draws to `width: 100%; height: 100%` (an
  `<svg>` with a `viewBox`, say) fills it and scales when it is resized;
- `look`, the screen's look;
- `write(name, value)`, which writes one tag on the controller and resolves
  to `null` once it landed, or to the reason it didn't.

So a filter cell can carry its own Backwash button, placed with
`"props": { "request": "F2_BackwashReq" }` and `"bind": { "filterState":
"F2_State" }`:

```svelte
<script lang="ts">
	let { filterState = 1, label = '', request = '', write }: {
		filterState?: number;
		label?: string;
		/** The tag a press writes, set in the document's `props`. */
		request?: string;
		write?: (name: string, value: unknown) => Promise<string | null>;
	} = $props();
	let error = $state('');
	async function backwash() {
		error = (await write?.(request, true)) ?? '';
	}
</script>

<div class="cell">
	<b>{label}</b>
	<button type="button" onclick={backwash} disabled={filterState !== 1}>Backwash</button>
	{#if error}<small>{error}</small>{/if}
</div>
```

Don't name a prop or variable `state` in a component that uses
`$state(...)`: Svelte then reads `$state` as a store subscription to it,
and the component throws when it mounts. `naut hmi build` stops on it.

Import the kit's helpers and drawings from `@joyautomation/nautilus-hmi`.

An operator picks a light or a dark theme, so colour a component from the
kit's tokens rather than hex: text in `var(--ink)`, `var(--ink-2)` or
`var(--muted)`; grounds in `var(--bg)`, `var(--surface)` and
`var(--surface-2)`; outlines in `var(--edge)`; state in `var(--good)`,
`var(--warn)` and `var(--crit)`. In both themes, the text tokens and the state tokens hold AA text
contrast (4.5:1) on every ground, and `--edge` holds AA non-text contrast
(3:1). The built-in dashboard follows the same tokens. The 3D scene's alarm
marker colours are fixed hex values drawn on a canvas, not these tokens, and
this claim does not cover them. The kit's palette test checks all of these.
A hex chosen for one theme is
unreadable in the other, which `naut check` reports.

A `{Name}.component.json` beside the component gives it pipe ports and
its examples: the props for each state it draws, by name.

```json
{
  "ports": [
    { "name": "influent", "x": 0.5, "y": 0 },
    { "name": "effluent", "x": 0.25, "y": 1 },
    { "name": "air", "x": 0, "y": 0.85 }
  ],
  "examples": {
    "in service": { "label": "F-2", "level": 5.8, "filterState": 1 },
    "washing": { "label": "F-2", "level": 2.1, "filterState": 3 },
    "out of service": { "label": "F-2", "level": 0, "filterState": 0 }
  }
}
```

Every screen naut builds, an app of your own included (unless it has a
page there already), has a `/components` page. It draws each of the
project's components (each a mimic places, and each with a
`{Name}.component.json`) in each of its examples, at the size the screen
gives it, and `naut check` renders that page like any other: a state that
throws, or reads badly in one theme, shows up there before the plant
reaches it. A component on a screen with no examples is a warning.

Each port's `x` and `y` are fractions of the box. With `"part": "<name>"`
they are fractions of an element the component marks
`data-part="<name>"` instead, so the port stays on that part at any size.
Open the `.svelte` and press the preview button in the editor title to see
it render with its first example (or `"preview": {"props": {...}}`, which
the props strip there writes) as you type; there, you can also drag the
ports into place.

## Units: what repeats, written once

Four filters, each with six valves and their pipes, is the same drawing
four times. Write it once in the mimic's `units`, and naut draws it once
per value of `each`:

```json
"units": [
  {
    "id": "filter",
    "each": [1, 2, 3, 4],
    "step": [420, 0],
    "equipment": [
      { "id": "F{n}", "component": "FilterCell", "x": 230, "y": 370,
        "props": { "label": "F-{n}" }, "bind": { "level": "F{n}_Level" } },
      { "id": "F{n}_INF", "component": "IsaValve", "x": 335, "y": 300,
        "bind": { "zso": "F{n}_INF_ZSO", "zsc": "F{n}_INF_ZSC" } }
    ],
    "pipes": [
      { "id": "F{n}_inf", "points": [[355, 270]], "to": { "equip": "F{n}_INF", "port": "a" } }
    ],
    "labels": [{ "text": "F-{n}", "x": 240, "y": 680 }]
  }
]
```

- `{n}` in any string (an id, a tag in `bind`, a label, the equipment a
  pipe ends on) becomes each value in turn. A string that is exactly
  `"{n}"` becomes the value itself, so `"props": { "n": "{n}" }` passes the
  number. `"as": "p"` names a different placeholder, `{p}`.
- The first copy sits where it's written; each next one moves by `step`
  (`[dx, dy]`, canvas units).
- A copy is equipment, pipes and labels like any other: `naut check`
  checks its tags and ports, ids must be unique (put `{n}` in them), and
  a pipe outside the unit can end on a copy (`"equip": "F3_EFF"`).
- The editor shows the copies outlined and locked; change them in the
  unit, in the file.

## A P&ID, step by step

1. **Lay out the process** with equipment: built-ins where they fit, your
   own components where they don't (a filter cell, say), and what repeats
   per unit in `units`, written once.
2. **Give each component its ports** in its `.component.json`, where the
   plant's pipes meet it.
3. **Run the pipes** between ports, anchored at both ends, in the
   direction the process flows, and bind `flowing` to what proves the flow
   (a pump running, a valve's open limit switch).
4. **Add the readouts** as `labels` with `bind`, beside what they measure,
   with the instrument's tag number in `text`.
5. **Put the controls on the drawing** next to what they command, with
   `disabled` (and `disabledReason`) bound so a command the program would
   ignore can't be pressed.
6. **Run it**: `naut run`, then open <http://localhost:8080>: the screen,
   live, for the operator. In VS Code, open the `*.mimic.json` with live
   values on to operate it while you edit.

## Serving the screens

`naut run` builds the project's screens itself (no Node, no npm) and
serves them at `/`, with the engineering dashboard moved to `/_nautilus/`:

- **With no `server.hmi`**, a project with `*.mimic.json` files gets a page
  for each: the first at `/`, the others by file name
  (`screens/pumps.mimic.json` is `/pumps`), under a bar with the project's
  name and the first screen's `description`, the pages, Diagnostics
  (the controller's scan timing and field drivers), Parameters (the
  setpoints against the manifest's `init:`), the shift Log (with every
  note on equipment, tags and alarms listed under it), and Configuration
  (the drivers and devices as forms; shown only to a session that holds the
  `config` permission), and the active alarms
  (the banner opens `/alarms`, to acknowledge and shelve them). The bar also
  has Ack all, who is signed in with Sign out, the connection and a theme switch. The pages are live and their
  controls write, as in the editor; a click on equipment with a `panel`
  opens it. Each page shows its whole
  drawing at once, fitted to the window's width and height and centred,
  so draw the canvas for the window it's seen in: about 1880×1000 fills a
  1920×1080 screen under the bar. A taller canvas is drawn smaller, not
  cut off. In an app, `<Mimic {doc} fit="contain" />` does the same in a
  container that has a height of its own; the default, `fit="width"`,
  fills the width and lets a tall drawing run on below.
- **For more than mimics**, write the screen as an app and point
  `server.hmi` at its folder: `src/routes/+page.svelte` is `/`,
  `src/routes/trends/+page.svelte` is `/trends`, a `+layout.svelte` wraps
  the pages under it, `+page.js` and `+layout.js` `load` functions run in
  the browser, components go in `src/lib` (imported as `$lib/...`), and
  `static/` is served as it is. That is SvelteKit's layout, client-side:
  the same folder also builds with SvelteKit and npm. Go is the only
  backend, so there are no `+server.js` or `+page.server.js` files: a page
  reads the controller through the [tag API](/guides/http-api/).
  A folder may have any name: `src/routes/pump station/` is
  `/pump%20station`. A `(group)` folder is not part of the address.

A screen imports Svelte, the HMI kit, the 3D kit
(`@joyautomation/nautilus-hmi-3d`), three and Threlte (`@threlte/core`,
`@threlte/extras`), which `naut` carries, and the project's own files.

### Files outside the project

The build of the screens reads only the project's files, in `naut check`,
`naut run`, `naut build` and `naut hmi build` alike. An import, an
`import.meta.glob`, a `url()`, a drawing, a `static/` file or any other
file of the screens that lies outside the project (the folder with
`nautilus.yaml` in it), or in its `.git`, is an error that names it
(`hmi/outside-project`). A link that leads out counts as outside.
This is a rule of the build: `naut check` also checks each drawing against the
project's tags, and that part still reads a drawing that is a link out.

A finished build that `naut` only serves (`server.hmi` names the output of your
own npm build) follows the same rule: a link in it may lead to another place in
the project. One that leads out of the project, or into `.git`, or to a key,
a certificate store or an audit journal naut keeps in the project, is answered
with 404 and named once in the log, and `naut build` fails and names it. If the
folder itself is a link out of the project, `naut run` serves the built-in
dashboard.

Where projects of one repository share code, keep the shared files inside the
project, or name their directory when you start naut:

```sh
NAUT_HMI_SHARED=../shared naut check .
```

`NAUT_HMI_SHARED` takes several directories, separated as in `PATH`, and a
relative one is relative to where naut is started. It is for the person who
starts naut to set, so `nautilus.yaml` has no key for it. Set it for `naut run`
too, in its service file if it has one: without it naut serves the built-in
dashboard in place of the screens, and says so there and where it prints. A
controller made by `naut build` carries its screens built and needs nothing.
For a project you did not write, use
[`naut check --sim-only`](/guides/machine-output/#checking-a-project-you-do-not-trust),
which ignores the variable.

Upgrading: up to v0.24.0, screens could use files outside the project. A
project whose screens do now fails `naut check` and `naut build`, and `naut run`
serves the built-in dashboard until the files are moved or
`NAUT_HMI_SHARED` names their directory. The same goes for a finished build
with links that lead out of the project.

`naut check` checks every mimic against the project (each tag a binding,
a label or a control names is declared, each pipe ends on a port its
equipment has) and builds the screens; `naut hmi build` builds them alone,
the same way, without running them. On a screen that has pipes it also warns
(`mimics/unpiped`) of a pump or valve that no pipe is anchored to or drawn
through; `check: disable: [mimics/unpiped]` switches that off, for a screen
that uses the Pump symbol for something with no line, such as an agitator.
A port's `x` and `y` are fractions of the box, so a pipe that ends on a port
more than half a box outside it (a value in pixels) is an error, and one a
little outside is a warning (`mimics/port-outside`). A port on a `part` is a fraction of the
part, so it is only warned of, and only when it is that far out.
Both list what is wrong, each with its
file and line: a component that names
a prop `state` and also uses `$state(...)` (Svelte then reads `$state` as
a store, and the component throws when it mounts), an import `naut`
doesn't carry, a component a mimic names that isn't in the project.
`naut build` builds them into the controller it makes, so the controller
serves them as they are.

With Chrome, Chromium or Edge on the machine, `naut check` then opens each
page of the built screen at desktop and phone size and reports what a
person would see wrong:

- a page that throws, or comes up blank (an error). `window.onerror`
  returning `true` hides an error from the browser, not from the check;
- a page whose address is also a file, such as `static/x.html` beside the
  page `x.html`: the server sends the file (an error);
- a page its own address does not open: two folders with the same address,
  or none found there (an error);
- a pipe that draws nothing, naming the end that isn't there (an error);
- a shape drawn far outside its own drawing, usually a coordinate passed
  as text (`y="130"`, so `y + 8` is `"1308"`) (a warning);
- a drawing that runs past the bottom of a 1920×1080 window, or one
  fitted so small that 14 px text reads under 10.5 px, with the room it
  had to fill (a warning);
- text that is hard to read: under WCAG's 4.5:1 contrast against what is
  drawn behind it (3:1 for large text), measured from a screenshot, in
  the light theme and the dark one for a page on the kit's theme; or
  drawn under 9 px (a warning);
- a page that scrolls sideways on a 390 px phone (a warning).

Upgrading: up to v0.24.0, `naut check` did not open a page in a `(group)`
folder, or one whose folder name has a space, a non-ASCII letter, `%`, `#`
or `?`: it looked at "Not found" and reported no error. It opens them now,
so a project with such pages may see errors for the first time. They are
real: an operator would see the same.

The screen is served from naut's own server over the project's runtime
without scanning it: no driver starts, no write reaches anything, and
every tag shows its initial value. `NAUT_BROWSER` names the browser to
use (`NAUT_BROWSER=none`, or `naut check -render=false`, skips it). A
screen naut generates whole (the plant model's asset and area pages, with
no app and no mimic of the project's) is built but not rendered: nothing
on it is the project's to lay out.
`naut check` waits up to two minutes for the browser to start;
`NAUT_BROWSER_START_TIMEOUT` (`5m`, `90s`) changes that on a slow machine.
The whole render of a project's screens gets 3 minutes;
`NAUT_RENDER_TIMEOUT` (`10m`) changes that.
Without a browser, `naut check` says the screen wasn't rendered and
carries on.
