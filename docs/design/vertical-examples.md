# Design: example plants across industries

Status: **agreed** (2026-12-30) for the two plants to build now, the conveyor
line and water treatment dosing, and for the order. No example code yet. James
asked for examples in different verticals "with many iterations of equipment
templates". "Iterations" means kinds of equipment, several per plant (Pump,
peristaltic Pump, DOL Motor, ...). The types James named: valves, heat
exchangers, tanks, mixers, conveyors, instruments of various kinds, and more.

## Candidates

The lift station is already agreed as the starter plant. The conveyor line and
water treatment dosing are built now. HVAC, batch / food and the wellpad were
suggested in planning and stay candidates. James decides on more after looking
at the first two.

| Plant | Source | Templates and kinds | What it must prove |
|---|---|---|---|
| Lift station | agreed | Tank (wet well), Pump x2 (`vfd`, or `grinder`), Valve, Loop (LIC) | duty and standby: pumps rotate, the standby takes over on a fault, level holds |
| Conveyor line | agreed, build now | Conveyor x3, Motor, Motor `dol`, Valve (gate), Tank (bin) | a line starts from the downstream end; a pull cord or stall stops everything feeding it |
| Water treatment dosing | agreed, build now | Pump `vfd` x2, Pump `peristaltic` x2, Tank, Valve, Loop (FIC) | dosing follows flow; a tube leak changes over; tube wear survives a restart |
| HVAC air handler | suggested | Motor (fan), Motor `dol`, Loop (TIC, both directions), Valve (damper), modulating valve | loops in cascade; fan proof gates heating and cooling |
| Batch / food | suggested | Tank x3, Valve x6, Pump `pd`, Motor `dol` (agitator), Loop (TIC) | an SFC recipe runs on template equipment, with hold and abort |
| Oil and gas wellpad | suggested | Pump `pd`, Valve x3, Tank x2, Loop (PIC, LIC), modulating valve | a remote site: Sparkplug edge node and host, high-pressure and high-level shutdown |

Equipment counts are a starting size. Generic plants only: no real site, client
or tag names.

## Later candidates

The verticals James named, to be chosen from after the first two. The equipment
columns are a first estimate, not a design; each plant gets its own look before
it is built. "Instruments" means transmitters and analyzers with no loop.

| Vertical | Equipment types it needs | Not on main |
|---|---|---|
| Anion exchange | tanks (vessels), valves, pumps, instruments | instruments |
| GAC (granular activated carbon) | tanks (vessels), valves, pumps, instruments | instruments |
| Sequencing batch reactor | tanks, mixers, pumps, valves, blowers (motors), instruments | mixer, instruments |
| Reverse osmosis | pumps, valves, modulating valve, tanks, membrane skid, instruments | modulating valve, membrane skid, instruments |
| UV disinfection | UV reactor, valves, instruments | UV reactor, instruments |
| Pasteurization | heat exchangers, pumps (`pd`), valves, modulating valve, tanks, loops, instruments | heat exchanger, `pd`, modulating valve, instruments |
| Filler | conveyors, valves (fill heads), tanks, instruments | instruments, fill sequence |
| Brew house | tanks, mixers, heat exchangers, pumps, valves, modulating valve, instruments | mixer, heat exchanger, modulating valve, instruments |
| Anneal furnace | heating zones, loops, motors (fans), conveyors, modulating valve, instruments | heating zone, modulating valve, instruments |
| Presses | presses, conveyors, pumps (hydraulic), valves, instruments | press, instruments |

His list ended "etc", so it is not closed.

## What is missing today

| Template or kind | State | Needed by |
|---|---|---|
| Pump, peristaltic Pump, `vfd` Pump, Motor, `dol` Motor, Valve (on/off), Conveyor, Tank, Loop | on main | all |
| Pump `grinder` | open pull request | lift station (option) |
| Modulating valve | missing: `Valve` is open/closed, so a Loop's `OutPct` can drive only a drive's speed. **Next equipment type** | HVAC, wellpad, several later candidates |
| Pump `pd` | design note only | batch, wellpad, pasteurization |
| Heat exchanger, mixer | missing | pasteurization, brew house, sequencing batch reactor |
| Instrument with no loop (flow, pressure, analyzer) | missing; a Loop in manual can stand in | most later candidates |

## Order

1. Lift station.
2. Conveyor line.
3. Water treatment dosing.
4. Then by fewest missing equipment types first.

Conveyor and water dosing need nothing that is not on main. The next equipment
type is the modulating valve; after it, HVAC has nothing missing, and then
`pd` serves batch / food and the wellpad.

## How an example is built

Start from `naut new --template minimal` and `naut equipment add`. That was
tried with twelve pieces, every template and kind on main at the time (before `vfd`): `naut check` was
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

`examples/plants/<name>/`, beside the existing examples.
`lift-station` and `batch-skid` show languages and field drivers in depth and
are used by the docs, so they stay. CI already runs `naut check` and
`naut test` on every `nautilus.yaml` under `examples/`. Putting a plant in the
playground, or giving it a 3D scene, is a separate decision.

## Targets

The twelve-piece plant checked clean for the default and Siemens
targets. It did **not** check for Logix. In the template files the causes are:

- `R_TRIG` instances (Motor, `dol` Motor, Valve and Conveyor blocks, and the
  shared start/stop block both pumps and motors use);
- `MIN()` in the Valve simulator;
- an integer-to-REAL conversion in the peristaltic pump's block.

Tank and Loop raised none. The starter's own program also uses `LIMIT()`. No
example claims a Logix build until these are fixed. Nothing here has been run
on a PLC.
