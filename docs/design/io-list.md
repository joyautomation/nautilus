# Design: the I/O list

#1706, part 1 of the agentic front half (#1705). Builds on the plant model
([plant-model.md](plant-model.md)) and the struct wiring
([one-struct-model.md](one-struct-model.md)). Status: **headline approved by
naut-lead (2026-12-03)**, answers to its questions a–c recorded in §14; this
brief is under review.

## 0. Why

A customer hands over a control narrative and I/O drawings. The I/O drawings
reduce to a table every integrator keeps: one row per field signal, what it
is, where it lands. nautilus has no such file. I/O enters one way per
protocol (a Modbus device map, device profiles, the L5X, PLCnext, EPIC and
OPC UA imports), each naming tags its own way, and `naut tags import-csv` has
no address, module or channel column. The lift-station field build needs a
glue program (`field_map.st`) only to rename the remote-I/O points onto the
names its programs use, because the Modbus import prefixes every tag with the
instance id.

An agent working from drawings needs one place to write what it read, and a
person needs one place to review it. Tags, driver bindings, the checkout
sheet and vendor alias tags follow from that one place, and are never kept
beside it.

## 1. The file

`io.yaml`, named once in the manifest:

```yaml
io-list: io.yaml                     # or, in a build that binds nothing (§4.5):
io-list: { file: io.yaml, bind: false }
```

```yaml
modules:
  # A remote-I/O rack on Modbus: channel groups map a channel number to an address.
  - id: RIO
    driver: modbus
    endpoint: 192.168.20.20
    unit-id: 3
    desc: "Wet-well remote I/O"
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
  # A networked device with no channel groups: each row gives its own address.
  - { id: VFD1, driver: modbus, endpoint: 192.168.20.11, unit-id: 1, desc: "P-101 VFD" }
  # A Logix rack module: no nautilus driver; its rows become alias tags (§7).
  - { id: S3, part: 1756-IB16, slot: 3, kind: DI, channels: 16, alias: "Local:3:I.Data.{ch}" }

signals:
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 100], unit: "%",
      instrument: LIT-101, desc: "Wet-well level", doc: "IO-01 sh.3" }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0, instrument: LSHH-101, desc: "High-high float" }
  - { signal: P101.Running, at: VFD1, table: holding, address: 2000, format: "bit:0", desc: "Running" }
  - { signal: P101.RunCmd, kind: DO, at: VFD1, table: holding, address: 2100, format: "bit:0", desc: "Run command" }
  - { signal: Mixer.Running, at: S3.2 }
  - { at: RIO.DI6, spare: true }
```

### 1.1 Modules

What a row is wired to. Ids are unique within the list and share the `at:`
namespace with `devices:` row names (§3.3): a clash is an error.

| Key | Meaning |
|---|---|
| `id` | identifier, unique; never a plant id's meaning, only a name for the hardware |
| `driver` | a `drivers:` entry by name, or a driver type when the project has exactly one of it (the wiring rule, one-struct-model §1). Absent for a vendor rack module |
| `endpoint`, `unit-id`, … | the driver's connection keys, as a `devices:` row or a wiring source gives them. One Modbus source per module |
| `groups` | channel groups by kind (`DI`, `DO`, `AI`, `AO`): `channels` (count), `first` (number of the first channel as printed on the module and the drawing, default 0), `base` (address of the first channel, default 0), and the driver's own address columns (`table`, `format`, …) and `raw` |
| `part`, `slot`, `kind`, `channels` | a single-kind module (a rack card). When a module catalog exists (part 6; EPIC's and three PLCnext entries exist today) `part` supplies `kind` and `channels`, and given ones are checked against it |
| `alias` | the vendor address of channel `{ch}` (§7) |
| `desc`, `doc` | text; the drawing sheet the module appears on |

A module with no `groups` and no `kind` is a **networked device**: its rows
give the driver's address columns themselves (`table`, `address`, `format`,
`scale`, `rewrite` for Modbus), as a wiring member does. This is how a VFD's
registers enter the list without a device profile.

### 1.2 Signals

| Key | Meaning |
|---|---|
| `signal` | `<equipment>.<name>`. The equipment is a `plant.yaml` id (§9); the name is an identifier. Required except on a spare |
| `at` | `MODULE.CH` (a channel), `MODULE` (a networked device, with address columns on the row), or `DEVICE.POINT` (a point of a `devices:` row, §3.3) |
| `tag` | the program-facing name, when the default (§2) is not it |
| `kind` | `DI`, `DO`, `AI`, `AO`. Taken from the channel; given, it is checked against it. Required on a networked-device row unless the type and `writable` decide it (BOOL read DI, BOOL written DO, numeric AI/AO) |
| `type` | IEC type. Default BOOL for DI/DO, REAL for AI/AO |
| `range`, `unit` | engineering range and unit (AI/AO) |
| `raw` | raw range at the channel, when the group's is not it |
| `scale`, `offset` | the driver's own columns, instead of `range`+`raw`; both forms on one row is an error |
| `init` | first value (default false / 0.0) |
| `fail` | the state on loss of the I/O (§5). Recorded; never implied to be enforced |
| `instrument` | the ISA tag number on the drawing (`LIT-101`) |
| `desc` | description; becomes the tag's `desc` |
| `doc`, `unverified` | where the row was read (`"IO-01 sh.3"`), or `unverified: true`, as profile points do (§10) |
| `spare` | a channel deliberately unused: only `at`, `desc`, `doc` |
| `allow` | `{ IO0xx: "reason" }`: silences one warning on this row (§6) |
| driver columns | on a networked-device row: `table`, `address`, `format`, `scale`, `offset`, `rewrite`, `scan-class` (Modbus); the driver's manifest columns, as in wiring |

## 2. Naming

The signal (`P101.Running`) is the engineering identity; the tag is what a
program reads. The default tag is:

- `<equipment tag>.<name>` when the plant equipment has a `tag:` that is a
  struct (a member: `P101.Running`);
- `<equipment>_<name>` otherwise (a scalar: `P101_Running`).

`tag:` overrides it, for names a list or a drawing already carries
(`LIT101_Level` on equipment `WetWell`). There is no other derivation and no
rename step: the binding attaches to that name directly. That is what makes
`field_map.st` unnecessary.

## 3. What a row becomes

Resolved at load, as `devices:` rows are (`devbind`): the drivers are handed
the ordinary manifests their own files would decode to, and never learn of
the list. Nothing generated is written to disk except by an explicit command
(`naut checkout init`, `naut io export`).

### 3.1 A scalar row

Declares the tag: role `input` for DI/AI, `output` for DO/AO; `type`, `init`,
`unit`, `desc` from the row. Adds a binding to the module's driver, merged
into that driver's manifest as `devbind.ModbusManifest` merges device points
(`devbind/modbus.go`): the module is one source, each row one tag binding at
`base + (ch - first)` with the group's columns, or at the row's own columns
on a networked device. DO/AO rows bind writable.

The same driver may also have a manifest file of its own (lift-station's
goes away, §12, but a project may keep one): bindings from both are merged,
and a tag bound twice is an error naming both places.

### 3.2 A member row

A dotted tag (`P101.Running`, the default or given) binds a member of a
struct tag. The row becomes that instance's per-instance `wire:` entry
(one-struct-model §1, `wiring.Instance.Wire`), so `wirebind` derives the
binding exactly as for a hand-written one. A member the type's wiring
already binds is an error: a member has one owner. The struct tag itself is
declared where it is today (`tags:`, `instances:`), not by the list.

### 3.3 A device point

`at: P101.Speed` where `P101` is a `devices:` row: the device keeps its own
binding (from its profile). The row lists the signal for people, checkout and
the documents, and `naut check` holds it to the profile (the point exists;
kind and type fit). The tag is the device's member (`P101.Speed`); a `tag:`
that names anything else is an error. No second binding is made.

### 3.4 A Logix rack row

A module with `alias:` and no `driver`: the row's tag is declared, unbound
in nautilus, and carries `alias: Local:3:I.Data.2` as if written on the tag
(§7).

### 3.5 Bindings off

`io-list: { file: io.yaml, bind: false }` declares every tag (§3.1, §3.4) and
binds none: no driver binding, no `wire:` entry, no alias. The bench build
uses it, so the bench and field builds name the station's I/O once (§12). A
program may write an `input` tag under the memory driver (checked
2026-12-03), so a bench simulation keeps writing the list's inputs. `naut
check` prints one info line ("io list: bindings off, N signals declared, none
bound") and no per-row warning about binding or `fail:` (§5).

`naut io render` prints what was derived: tags, each driver's bindings, the
`wire:` entries, the aliases, and per row whether its `fail:` is enforced.

## 4. Ranges and scaling

`range: [lo, hi]` with `raw: [rlo, rhi]` (the row's, else the group's) gives
`scale = (hi-lo)/(rhi-rlo)`, `offset = lo - rlo*scale`, in the driver's own
columns (Modbus `scale`/`offset`, PLCnext `scale`/`bias`, EPIC `lo`/`hi`). An
AI or AO without a range is an error; a range without a raw range (on the row
or the group) is an error unless the driver delivers engineering units (EPIC).

## 5. Fail-state

`fail:` is what the signal does when its I/O is lost: for DO `off`, `on` or
`hold`; for AO `hold` or a value; for DI/AI the value the program should see.
Engineers write it in I/O lists; it is a safety statement, so it must never
look enforced when it is not.

- It is **enforced** only where a driver can do it: today the PLCnext output
  watchdog for `fail: off` on its outputs. Modbus, OPC UA and a Logix rack
  enforce nothing from nautilus (the device's or module's own configuration
  decides).
- `substitutes:` is not used: it is operator-granted substitution, not an
  automatic value on loss.
- Every other `fail:` row gets warning **IO020** "fail: recorded, not
  enforced by <driver>", silenceable on the row with a reason that says where
  it *is* enforced (`allow: { IO020: "drive comm-loss action = stop, param
  F-123" }`).
- `naut io render`, the checkout sheet and later the rendered I/O list print
  "recorded, not enforced" beside it.

## 6. `naut check`

IDs `IO0xx`. Errors are never silenceable; each warning is, per row with
`allow:` (a reason required) or project-wide with `check.disable:`.

| ID | Kind | Rule |
|---|---|---|
| IO001 | error | `signal`'s equipment is not a plant id, or no `plant:` is named |
| IO002 | error | `at` names no module, channel, device or point |
| IO003 | error | `kind` or `type` does not fit the channel, group, catalog entry or profile point |
| IO004 | error | a channel (or a networked address) used by two rows |
| IO005 | error | a tag declared twice: by the list and in `tags:`/a tag file/a device, or by two rows |
| IO006 | error | AI/AO with no range, or range with no raw range (§4); `scale` and `range` on one row |
| IO007 | error | a member row on a member its wiring already binds; a device-point row whose `tag:` is not the device's member |
| IO008 | error | a module key the driver does not take; a module id that is also a `devices:` row |
| IO010 | warning | an input no program reads, or an output no program writes (`spare: true` is the deliberate way out) |
| IO011 | error | a program reads or writes a spare's tag |
| IO012 | warning | an `unverified: true` row |
| IO020 | warning | `fail:` recorded, not enforced (§5) |

Unknown keys anywhere in the file are errors with a did-you-mean (an invented
column is caught, not ignored). With `--target logix`, the aliases go through
the existing `logix/io-module` rule against `target.logix.hardware`.

## 7. Vendor aliases

A Logix rack module's `alias:` template with `{ch}` gives each row's alias
(`Local:3:I.Data.2`; analog cards `Local:5:I.Ch{ch}Data`). The writer already
emits an alias tag for a tag's `alias:` (logix/writer/emit.go) and the
hardware rule already holds it to the L5X modules; the list only supplies the
key. When a catalog exists, `part:` supplies the template. Siemens has no tag
table output today; `%I`/`%Q` addresses from a module's start address are
slice 4.

## 8. Source format and the CSV round trip

**YAML is the source** (approved, §14a): comments, the editor schema, strict
keys (an invented column is an error, which the eval measures), the same
row-per-line shape as `plant.yaml`, and nested module definitions.

- `naut io export [-o io-list.csv]` writes the signals as CSV, one column per
  key, modules as a second file (`-modules modules.csv`) or omitted. It says
  that comments do not survive.
- `naut io import <file.csv>` merges by `signal` (by `at` for spares): new rows
  added, changed rows updated, rows the CSV lacks listed and kept unless
  `-prune`. It prints what it did and never deletes silently. Unknown columns
  are refused, naming the known ones.
- **xlsx is a later slice.** It adds a dependency; naut-lead is asking James
  whether engineers need it sooner.

## 9. The plant

Every signal hangs off a `plant.yaml` equipment id. Two changes to the
plant's rules (plant-model.md §1):

- Equipment may have **neither** `tag` nor `device` when the I/O list gives it
  at least one signal: its signals are its tags (lift-station's WetWell has
  scalar tags and no struct). Neither, and no signal, stays an error.
- Panel signals (E-stop, control power healthy) get a plant row of their own,
  type `Panel`. Spares need no equipment.

## 10. How it relates to what exists

- **`tags:` and tag files** keep every tag that is not field I/O (setpoints,
  state). A tag in both is IO005.
- **`devices:` rows and profiles** keep their own bindings; a row may list a
  device point (§3.3). Profiles stay the place for a device's register map
  when several projects share it; a one-off device can live in the list as a
  networked-device module.
- **The Modbus device map** (`naut modbus import`) keeps working. The list
  replaces it where names matter, since it binds names directly.
- **Importers** are unchanged in slice 1. In slice 4, `naut logix import`,
  `naut plcnext import` and `naut optommp import` gain `--io-list`, writing
  modules and rows (they already know module and channel), instead of a tag
  file and a manifest.
- **`naut tags import-csv`** stays, for non-I/O tags.
- **AGENTS.md** gains an `agents/io.md` section: read I/O from the drawing
  into `io.yaml`, cite each row's sheet in `doc:`, never invent a channel,
  mark what you could not read `unverified: true`, run `naut check`, and
  give `fail:` only as the drawing states it.

## 11. `naut checkout init`

With a list, `init` writes one checkout row per non-spare signal from it,
not from the tags: `kind` from the row, `address` = `at` (and the alias when
there is one), `equipment` from the signal, `area` from the plant, `desc`,
and for AI/AO the range as the expected low, mid and high readings. Member
and device-point rows are listed too (today struct members are skipped). A
`fail:` row's line says "recorded, not enforced" where §5 says so. Without a
list, `init` works as today.

## 12. Lift-station

The done criterion: the field build drops `field_map.st` and is driven by the
list.

- `plant.yaml`: area Station; equipment `WetWell` (Tank), `P101`, `P102`
  (CentrifugalPump), each with signals and no tag.
- `io.yaml`: module `RIO` (the 8 points, as groups `DI` and `AI`), modules
  `VFD1`, `VFD2` (networked devices, 6 rows each: Running, VfdFault, SpeedHz,
  Amps, RunCmd, SpeedCmd), 20 signals. The status word (`P10x_Status`) is
  read by nothing and is dropped. Names come out as today: `LIT101_Level`,
  `LSHH101`, … by `tag:`; `P101_Running`, … by the default.
- `field.yaml` names `io-list: io.yaml`; drops the `field_map.st` task, the
  8 hand-declared tags, `tags/modbus.yaml` and `modbus_manifest.yaml`
  (`devices.yaml`, the device map, goes too).
- `nautilus.yaml` (bench) names `io-list: { file: io.yaml, bind: false }` and
  drops its 20 hand-declared process-value and command tags. `sim.st` writes
  the inputs as it does now.
- `lift-station_test.yaml` passes unchanged on the bench build; a field
  check test asserts the derived Modbus bindings equal today's
  `modbus_manifest.yaml` rows (for the 20 kept points) under the new names.

## 13. Requirement IDs (for part 3 and the eval)

The plant-sized eval narratives (#1707) number their requirements, and part
3's requirements file will use the same shape, so tests written now carry
over: **`R<n>` or `R<n>.<m>`** (`R3`, `R3.2`), unique in a project, assigned
once and never renumbered or reused (a dropped requirement leaves a gap). An
ID names a requirement, not a document position, even though a narrative
lists them in order. Part 3's headline may add scoping by area; if it does,
the eval tasks are renamed with it.

## 14. Decisions

From naut-lead on the headline, 2026-12-03:

- **a.** YAML is the source with a CSV round trip; xlsx a later slice, the
  lead is asking James whether sooner.
- **b.** The naming default with a `tag:` override (§2).
- **c.** The bench build names the list too, with bindings off (§3.5): one
  declaration of the station's I/O. The switch is one key and is in slice 1.
- `fail:` must never look enforced when it is not: IO020 and "recorded, not
  enforced" in render and checkout (§5).
- Requirement IDs use the shape part 3 will use (§13).

## 15. Context map

A new context, **I/O list**, a published language like the plant model:

- `internal/iolist`: the format and its own rules (module ids, channels,
  groups, duplicates, ranges, unknown keys). A leaf: standard library and YAML
  only. It knows neither the plant, the tags nor the drivers.
- `iobind`: derives what a list means (the tags, each driver's manifest
  additions, the `wire:` entries, the aliases), at `devbind`'s distance: it
  may import the drivers' manifest packages, `wiring` and `internal/iolist`;
  never `runtime`, `server`, `alarm`, `acceptance`. Field drivers never import
  it.
- The manifest (`internal/project`) reads `io-list:`, resolves signals against
  `internal/plant`, tags, `devices:` rows and programs, and runs §6.
- The CLI: `naut io render|export|import`, `naut checkout init`.
- Glossary rows: **Module** (Go module; PLCnext and EPIC manifests: a card in
  a slot; I/O list: anything a row is wired to, a card, a rack or a
  networked device) and **Signal** (I/O list: one row, `equipment.name`;
  elsewhere not a term). **Channel** already means a CIP connection
  (`channels:`); in the I/O list it is a point on a module. Say "I/O channel"
  when both are in play.

The map changes before the code (AGENTS.md).

## 16. Slices

1. Context-map rows; `internal/iolist`; `iobind` for Modbus modules (groups
   and networked devices) and scalar rows; `io-list:` in the manifest and
   schema, with `bind: false`; the plant rule change (§9); `naut check` §6;
   `naut io render`; lift-station (§12); `agents/io.md`.
2. Member rows (`wire:`), device-point rows, `naut checkout init` from the
   list, Logix rack aliases and the target rule.
3. `naut io export`/`import` (CSV); the list as eval input (#1707 task 3b).
4. Importers write rows (`--io-list`); EPIC and PLCnext modules; Siemens
   `%I`/`%Q` addresses; xlsx if James wants it.

Each slice is one PR off main, landed before the next is branched.

## 17. Not decided here

- Rendering the list as a document (part 5).
- Module catalogs beyond what exists (part 6).
- Analog alarm limits on a row (H/HH/L/LL). They belong to the requirements
  file (part 3) or `alarms:`, not to the wiring of a signal; a list that
  carries them is imported into those.
