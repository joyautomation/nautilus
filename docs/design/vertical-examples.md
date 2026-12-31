# Design: example plants across industries

Status: **headline, not agreed** (2026-12-30). No example code yet. James asked
for examples in different verticals "with many iterations of equipment
templates". This reads "iterations" as template and `--kind` variety (Pump,
peristaltic Pump, DOL Motor, ...). Which industries, how many and in what
order are his to choose.

## Candidates

The lift station is already agreed as the starter plant and is not chosen again
here. Batch/food, a conveyor line, HVAC and an oil and gas wellpad were
suggested in planning; water treatment dosing is added here. None of the five
is chosen.

| Plant | Source | Templates and kinds | What it must prove |
|---|---|---|---|
| Lift station | agreed | Tank (wet well), Pump x2 (`vfd`, or `grinder`), Valve, Loop (LIC) | duty and standby: pumps rotate, the standby takes over on a fault, level holds |
| Conveyor line | suggested | Conveyor x3, Motor, Motor `dol`, Valve (gate), Tank (bin) | a line starts from the downstream end; a pull cord or stall stops everything feeding it |
| Water treatment dosing | suggested | Pump `vfd` x2, Pump `peristaltic` x2, Tank, Valve, Loop (FIC) | dosing follows flow; a tube leak changes over; tube wear survives a restart |
| HVAC air handler | suggested | Motor (fan), Motor `dol`, Loop (TIC, both directions), Valve (damper), modulating valve | loops in cascade; fan proof gates heating and cooling |
| Batch / food | suggested | Tank x3, Valve x6, Pump `pd`, Motor `dol` (agitator), Loop (TIC) | an SFC recipe runs on template equipment, with hold and abort |
| Oil and gas wellpad | suggested | Pump `pd`, Valve x3, Tank x2, Loop (PIC, LIC), modulating valve | a remote site: Sparkplug edge node and host, high-pressure and high-level shutdown |

Equipment counts are a starting size. Generic plants only: no real site, client
or tag names.

## What is missing today

| Template or kind | State | Needed by |
|---|---|---|
| Pump, peristaltic Pump, Motor, `dol` Motor, Valve (on/off), Conveyor, Tank, Loop | on main | all |
| Pump `vfd` | open pull request | lift station, water dosing |
| Pump `grinder` | open pull request | lift station (option) |
| Pump `pd` | design note only | batch, wellpad |
| Modulating valve | missing: `Valve` is open/closed, so a Loop's `OutPct` can drive only a drive's speed | HVAC, wellpad |
| Flow or pressure transmitter with no loop | missing; a Loop in manual can stand in | optional |

## Proposed order

The lift station is first because it is agreed; it waits on `vfd`. The rest go
by fewest missing kinds.

1. Lift station.
2. Conveyor line: everything it needs is on main.
3. Water treatment dosing: needs `vfd` only.
4. HVAC: needs the modulating valve.
5. Batch / food: needs `pd`.
6. Oil and gas wellpad: needs `pd` and the modulating valve.

So the template order that serves the examples is `vfd`, modulating valve, `pd`.

## How an example is built

Start from `naut new --template minimal` and `naut equipment add`. That was
tried with twelve pieces, every template and kind on main: `naut check` was
clean and all 40 tests passed (the starter's own included). What `add` does not
give, and each example writes for itself:

- **Areas and flows.** The plant file has none, so there is no process picture.
- **A screen.** Asset pages are generated; a mimic is the project's.
- **Logic between equipment.** Interlocks, duty/standby and sequences go in the
  project's own programs, which write `Auto` and `AutoRun`.
- **A coupled simulation.** Each `{id}_sim` moves only its own equipment (a
  tank does not fill because a pump runs). An example replaces those tasks
  with one plant program. Some generated tests run on the `{id}_sim` task (a
  pump starting, a tank filling), so the plant program has to answer them or
  the example rewrites them and lists them as changed.

Template files stay byte for byte what `add` wrote. `naut equipment update`
is not built yet, so a test in `cmd/naut` adds the same equipment to a scratch
project and compares. A file an example has to change is listed in its README
and left out of the comparison.

## Where they live, and what they cost

Proposed: `examples/plants/<name>/`, beside the existing examples.
`lift-station` and `batch-skid` show languages and field drivers in depth and
are used by the docs, so they stay. CI already runs `naut check` and
`naut test` on every `nautilus.yaml` under `examples/`. Putting a plant in the
playground, or giving it a 3D scene, is a separate decision.

## Targets

On main today the twelve-piece plant checks clean for the default and Siemens
targets. It does **not** check for Logix. In the template files the causes are:

- `R_TRIG` instances (Motor, `dol` Motor, Valve and Conveyor blocks, and the
  shared start/stop block both pumps and motors use);
- `MIN()` in the Valve simulator;
- an integer-to-REAL conversion in the peristaltic pump's block.

Tank and Loop raised none. The starter's own program also uses `LIMIT()`. No
example claims a Logix build until these are fixed. Nothing here has been run
on a PLC.
