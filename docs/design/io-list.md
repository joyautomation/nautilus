# Design: the I/O list

#1706, part 1 of the agentic front half (#1705). Builds on the plant model
([plant-model.md](plant-model.md)) and the struct wiring
([one-struct-model.md](one-struct-model.md)). Status: **headline approved by
naut-lead (2026-12-03)**, with its answers recorded in §14. Fable review 1 is
folded in (§18), and so is its re-check.

## 0. Why

A customer hands over a control narrative and I/O drawings. The drawings come
down to a table that every integrator keeps: one row per field signal, saying
what it is and where it lands.

nautilus has no such file:

- I/O enters a different way for each protocol: a Modbus device map, device
  profiles, and the L5X, PLCnext, EPIC and OPC UA imports. Each names tags its
  own way.
- `naut tags import-csv` has no address, module or channel column.
- The lift-station field build needs a glue program, `field_map.st`, whose only
  job is to rename the remote-I/O points onto the names its programs use. The
  Modbus import prefixes every tag with the instance id.

An agent working from drawings needs one place to write what it read, and a
person needs one place to review it. Tags, driver bindings, the checkout sheet
and vendor alias tags all follow from that one place. They are never kept
beside it.

## 1. The file

`io.yaml` is named once in the manifest:

```yaml
io-list: io.yaml                          # field build: rows are bound
io-list: { file: io.yaml, bind: false }   # a build that binds nothing (§3.5)
```

```yaml
modules:
  # A remote-I/O rack on Modbus. Its channel groups map a channel number to an address.
  - id: RIO
    driver: modbus
    endpoint: 192.168.20.20
    unit-id: 3
    desc: "Wet-well remote I/O"
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
  # A networked device with no channel groups: each row gives its own address.
  - { id: P101, driver: modbus, endpoint: 192.168.20.11, unit-id: 1, desc: "P-101 VFD" }
  # A Logix rack card. It has no nautilus driver; its rows become alias tags (§7).
  - { id: S3, part: 1756-IB16, slot: 3, kind: DI, channels: 16, alias: "Local:3:I.Data.{ch}" }

signals:
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 100], unit: "%",
      instrument: LIT-101, desc: "Wet-well level", doc: "IO-01 sh.3" }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0, instrument: LSHH-101, desc: "High-high float" }
  - { signal: P101.Running, kind: DI, at: P101, table: holding, address: 2000, format: "bit:0" }
  - { signal: P101.RunCmd, kind: DO, at: P101, table: holding, address: 2100, format: "bit:0" }
  - { signal: Mixer.Running, at: S3.2 }
  - { at: RIO.DI6, spare: true }
```

### 1.1 Modules

A module is what a row is wired to. Module ids are unique within the list.
They share the `at:` namespace with `devices:` row names and wiring instances
(§3.3), and a clash between them is an error.

| Key | Meaning |
|---|---|
| `id` | identifier, unique within the list. It names the hardware only. It is also the driver source's id, so the companion tags (`<id>__Online`) keep the names they have today |
| `driver` | a `drivers:` entry by name, or a driver type when the project has exactly one of it (the wiring rule, one-struct-model §1). Absent on a vendor rack card |
| `endpoint`, `unit-id`, … | the driver's connection keys, as a `devices:` row or a wiring source gives them. Each module is one Modbus source |
| `groups` | channel groups by kind (`DI`, `DO`, `AI`, `AO`). Each has `channels` (the count); `first`, the number of the first channel as printed on the module and the drawing (default 0); `base`, the address of the first channel (default 0); the driver's own address columns (`table`, `format`, `scan-class`, …); and `raw` |
| `part`, `slot`, `kind`, `channels` | a single-kind rack card. Once a module catalog exists (part 6; EPIC and three PLCnext entries exist today), `part` supplies `kind` and `channels`, and any given values are checked against it |
| `alias` | the vendor address of channel `{ch}` (§7) |
| `desc`, `doc` | free text, and the drawing sheet the module appears on |

A module with no `groups` and no `kind` is a **networked device**. Its rows give
the driver's address columns themselves, as a wiring member does (`table`,
`address`, `format`, `scale`, `offset`, `rewrite` and `scan-class` for Modbus).
This is how a VFD's registers enter the list without a device profile. Column
names follow the wiring spelling (`scan-class`), not the manifest file's
(`scanclass`).

DI packed as the bits of one register is not a group form in slice 1. Each such
DI is written as a networked-device row with `format: "bit:N"`.

### 1.2 Signals

| Key | Meaning |
|---|---|
| `signal` | `<equipment>.<name>`. The equipment is a `plant.yaml` id (§9) and the name is an identifier. Required on every row except a spare |
| `at` | `MODULE.CH` (a channel); `MODULE` (a networked device, with the address columns on the row); or `X.POINT`, where `X` is a `devices:` row or a wiring instance (§3.3) |
| `tag` | the name programs use, when it is not the default (§2) |
| `kind` | `DI`, `DO`, `AI` or `AO`. On a channel it comes from the channel, and a given value is checked against it. **Required** on a networked-device row |
| `type` | the IEC type. Defaults: on a channel, BOOL for DI/DO and REAL for AI/AO. On a networked row it comes from `format` (`bit:N` and `bool` give BOOL; a word or float format with `scale`/`range` gives REAL; without them, the format's own integer type) |
| `range`, `unit` | engineering range and unit |
| `raw` | the raw range at the channel, when the group's is not it |
| `scale`, `offset` | the driver's own columns, used instead of `range` and `raw`. Giving both forms on one row is an error |
| `init` | the first value (default false or 0.0) |
| `fail` | the state on loss of the I/O (§5). It is recorded, and never presented as enforced unless it is |
| `monitor` | `true`: read by people (HMI, historian), not by a program (§6, IO010) |
| `instrument` | the ISA tag number on the drawing (`LIT-101`) |
| `desc` | description; it becomes the tag's `desc` |
| `doc`, `unverified` | where the row was read (`"IO-01 sh.3"`), or `unverified: true`. Same rule as profile points (§10) |
| `spare` | a channel deliberately left unused. A spare row has only `at`, `desc` and `doc` |
| `allow` | `{ IO0xx: "reason" }` silences one warning on this row (§6) |

## 2. Naming

The signal (`P101.Running`) is the engineering identity. The tag is what a
program reads. The default tag is:

- **for a row bound elsewhere** (`at:` names a device point or a wiring
  instance member, §3.3): the tag a program uses for it.
  - DI/AI: the member, e.g. `P101.Speed`.
  - DO/AO on a device point: the command tag, `P101_Speed`
    (`devbind.CommandTag`, devbind/devbind.go:603), because the member is its
    read-back. In `device-commands: members` projects it is `P101.Cmd.Speed`.
  - A wiring `to`/`both` member: the member.

  A `tag:` that names anything else is an error.
- **for every other row**: the scalar `<equipment>_<name>`, e.g. `P101_Running`.

`tag:` overrides the default for names a list or drawing already carries, such
as `LIT101_Level` on equipment `WetWell`. Nothing else derives a name, and
there is no rename step: the binding attaches to that name directly. That is
what makes `field_map.st` unnecessary.

The headline said a struct equipment tag makes the default a member. That
changed with review finding 3 (§18). A list row cannot create a member binding
on a struct, so the member form now applies only where something else already
binds the member.

Names are compared as the tag store compares them (`ir.NameKey`, which ignores
case).

## 3. What a row becomes

Rows are resolved at load, as `devices:` rows are (`devbind`). Each driver is
handed the ordinary manifest its own file would decode to, and never learns of
the list. Nothing derived is written to disk, except by an explicit command
(`naut checkout init`, `naut io export`, `naut io render -modbus`).

### 3.1 A scalar row (a channel or a networked device)

The row declares its tag:

- role `input` for DI/AI and `output` for DO/AO;
- `type`, `init`, `unit` and `desc` from the row.

It also adds a binding to the module's driver:

- The module is one Modbus source, with the module id as its source id.
- Each row is one tag binding: at `base + (ch - first)` with the group's columns,
  or at the row's own columns on a networked device. DO/AO rows bind writable.

The additions merge into the driver as `wirebind.MergeModbus` merges wired
sources (wirebind/modbus.go:124-150). That merge checks source ids and
`NameKey` names, and applies the endpoint rule (:139-141), which refuses a
module on an endpoint that a manifest file, a `devices:` row or a wiring
instance already polls. Because of that rule, two contributors never share an
endpoint, so overlapping addresses can only come from one module's own rows.
IO004 is new code in `iobind` over each module's rows. For writes it reuses
`writeSpan.overlaps` (wirebind/modbus.go:71, which today runs inside one
instance's build). The manifest's
gate on a Modbus driver that has no manifest file (`modbusManifest`,
internal/project/project_full.go:421) is extended, so that a driver whose only
bindings come from the list is accepted.

A driver can also keep a manifest file of its own (lift-station's goes away,
§12). That file covers other endpoints.

### 3.2 A member row on a plain struct

This is **not in slices 1–3.** A row cannot bind a member of a struct tag
declared in `tags:`:

- `wire:` exists only on wiring instances.
- It is accepted only on a member the type's wiring already wires `from`/`to`/
  `both`, through a source that wiring has (wiring/check.go:646-654).

So a list row cannot supply a member's address through `wire:`. A later slice
may bind member paths directly, the way `wirebind` names a binding by the
member's full path, once it is shown that the runtime delivers such a binding
for a tag with no wiring. Until then, an equipment's field signals are scalars
or members bound elsewhere (§3.3).

### 3.3 A row bound elsewhere

`at: P101.Speed`, where `P101` is a `devices:` row or a wiring instance:

- The device or the wiring keeps its own binding.
- The row lists the signal for people, for checkout and for the documents.
- `naut check` holds the row to what binds it. The member must exist and be read
  (`from`/a profile point) for DI/AI, or written (`to`/`both`/a writable point)
  for DO/AO. A given `type` must match.
- No second binding is made.

### 3.4 A Logix rack row

A module with `alias:` and no `driver`. The row's tag is declared and carries
`alias: Local:3:I.Data.2`, exactly as if the alias were written on the tag
(§7).

Nautilus itself never binds such a tag, so the project must say where it runs.
A bound rack row in a project with no `target.logix` is an error (IO009). A
bench that shares the list (`bind: false`, no `target.logix`) declares the
rows as plain tags, inputs as state (§3.5). Run natively for tests, the tag
behaves as any unbound input or output does today.

### 3.5 Bindings off

`io-list: { file: io.yaml, bind: false }` declares every tag and binds none:

- no driver binding, no alias;
- rows bound elsewhere (§3.3) are only checked.

The bench build uses it, so the bench and field builds name the station's I/O
once (§12).

**Inputs are declared `role: state` when bindings are off**, which is what the
bench declares by hand today. A bench simulation writes them, and `naut test`
holds a `given:` input at its value on every scan (checked 2026-12-03: a
program incrementing an input that a test gives stays at given+1). A program
therefore cannot drive an `input` under test. Outputs stay `output`.

Two rules keep `bind: false` from shipping to the field by mistake:

- **IO009 (error):** `bind: false` in a manifest that configures any field
  driver other than `memory`. A bench runs on `memory`; a field build has a
  real driver, and there `bind: false` is refused, whatever the modules'
  `driver:` keys say. Matching by name would let a typo or a renamed
  `drivers:` entry through.
- **IO009 (error):** `bind: false` with `target.logix` and any rack row.
  Bindings off drops the aliases, so a Logix build would write the rack tags
  as plain tags.
- With `bind: false`, a module's `driver:` is not resolved, so a bench with no
  such driver is not an error. With bindings on, a module whose driver does not
  resolve is IO008.

`naut check` prints one info line: "io list: bindings off, N signals declared
(inputs as state), none bound".

`naut io render` prints what was derived:

- the tags with their roles;
- each driver's bindings;
- the aliases;
- for each row, whether its `fail:` is enforced (§5) and what binds it.

`naut io render -modbus <module>` writes that module's derived bindings as a
`modbus_manifest.yaml`, for `naut modbus serve` and for anything else that
reads one (§12).

## 4. Ranges and scaling

From `range: [lo, hi]` and `raw: [rlo, rhi]` (the row's raw range, else the
group's), the list derives `scale = (hi-lo)/(rhi-rlo)` and
`offset = lo - rlo*scale`. These go into the driver's own columns: Modbus
`scale`/`offset`, PLCnext `scale`/`bias`, EPIC `lo`/`hi`.

An AI or AO row must give one form:

- `range` with a raw range (on the row or the group);
- `scale`/`offset` (a networked register already in engineering units);
- neither, on a channel whose driver delivers engineering units (EPIC).

Anything else is IO006.

## 5. Fail-state

`fail:` is what a signal does when its I/O is lost:

| Kind | Values |
|---|---|
| DO | `off`, `on`, `hold` |
| AO | `hold`, or a value |
| DI/AI | the value the program should see |

Engineers write this in I/O lists. It is a safety statement, so it must never
look enforced when it is not.

- **Enforced:** only where a driver does it. Today that is the PLCnext output
  watchdog, which zeroes the output frame (plcnext/driver.go:18-24). So it
  enforces `fail: off` on a PLCnext DO, and `fail: 0` on an AO whose zero is
  the raw zero.
- **Contradicted:** a `fail:` that the driver's own behaviour opposes is an
  error, **IO021**. An example is `on`, `hold` or a non-zero value on a PLCnext
  output with the watchdog on. Errors are never silenced.
- **Recorded, not enforced:** Modbus, OPC UA and a Logix rack enforce nothing
  from nautilus; the device's or module's own configuration decides. Every
  other `fail:` row gets **IO020** (warning), "fail: recorded, not enforced by
  <driver>". It is silenced only on the row, with a reason saying where it *is*
  enforced (`allow: { IO020: "drive comm-loss action = stop, param F-123" }`).
  IO020 is not accepted in `check.disable`, which takes no reason
  (project.go:235-249).
- **Not used:** `substitutes:`. It is substitution granted by an operator, not
  an automatic value on loss.
- **Takeover hold is independent.** `redundancy.takeover-hold.safe` is what an
  output gets during a redundancy takeover, and only Modbus writes it today
  (takeoverhold.go:110-120). `fail:` is loss of the I/O itself. Both may be
  given on one output, and neither implies the other. Render prints both.
- `naut io render` and the checkout sheet print "recorded, not enforced" beside
  each IO020 row (and so will the rendered I/O list, part 5).

## 6. `naut check`

The rules use IDs `IO0xx`. Errors are never silenceable. A warning is silenced
on its row with `allow:`, which needs a reason. IO010 and IO012 may also be
disabled project-wide in `check.disable`; IO020 may not (§5).

| ID | Kind | Rule |
|---|---|---|
| IO001 | error | the `signal`'s equipment is not a plant id, or no `plant:` is named |
| IO002 | error | `at` names no module, channel, device point or wiring member |
| IO003 | error | `kind` or `type` does not fit the channel, group, catalog entry, profile point or wiring member (§3.3); a networked row with no `kind`; a number not written in decimal (a leading zero, `0x`, `0o`, `0b` or `_`: YAML reads `010` as 8) |
| IO004 | error | within one module, two rows on one (table, address, bit) where either one writes. Reads may share a word: `Running` `bit:0` and `VfdFault` `bit:3` both read 2000. A channel used by two rows is the same error. Across contributors, the endpoint rule refuses a shared endpoint (§3.1) |
| IO005 | error | a tag declared twice (by `NameKey`): by the list and by `tags:`, a tag file, a device or wiring, or by two rows |
| IO006 | error | an AI/AO with no scaling form, or with two (§4); `scale: 0` |
| IO007 | error | a row bound elsewhere whose `tag:` is not that member (§2, §3.3) |
| IO008 | error | a module key the driver does not take; a module id that is also a `devices:` row or wiring instance; a module `driver:` that does not resolve while bindings are on |
| IO009 | error | `bind: false` with any field driver other than `memory`; `bind: false` with `target.logix` and a rack row; a bound rack row with no `target.logix` (§3.4, §3.5) |
| IO010 | warning | a hardwired input (a channel row) that nothing references. Nothing means: no program binds it (the reference analysis `naut check` already runs, check.go:998-1034; it tracks references, not reads or writes), and no alarm, mimic, scene or asset type names it. `monitor: true` marks an input that only people read. Networked-device inputs are telemetry and are not counted, as `naut check` already skips unbound inputs. A list output that no program binds gets the existing unbound-output warning (check.go:1032), not IO010. A generated asset page does not count as a reference |
| IO012 | warning | an `unverified: true` row |
| IO020 | warning | `fail:` recorded, not enforced (§5) |
| IO021 | error | `fail:` contradicted by the driver (§5) |

An unknown key anywhere in the file is an error with a did-you-mean, so an
invented column is caught, not ignored. With `--target logix`, the aliases go
through the existing `logix/io-module` rule against `target.logix.hardware`.

## 7. Vendor aliases

A Logix rack card's `alias:` template gives each row's alias by substituting
`{ch}`: `Local:3:I.Data.2`; on an analog card, `Local:5:I.Ch{ch}Data`.

- The writer already emits an alias tag for a tag's `alias:` (logix/writer/emit.go).
- The hardware rule already holds that alias to the L5X modules.
- The list only supplies the key.
- Once a catalog exists, `part:` supplies the template.

Siemens has no tag-table output today. Deriving `%I`/`%Q` addresses from a
module's start address is slice 4.

## 8. Source format and the CSV round trip

**YAML is the source** (approved, §14a), because:

- it keeps comments, and the editor has a schema for it;
- its keys are strict, so an invented column is an error (the eval measures
  this);
- it has the same row-per-line shape as `plant.yaml`;
- module definitions can nest.

The round trip:

- `naut io export [-o io-list.csv]` writes the signals as CSV, one column per
  key. Modules go to a second file (`-modules modules.csv`) or are left out.
  The command says that comments do not survive.
- `naut io import <file.csv>` merges by `signal` (by `at` for spares). New rows
  are added and changed rows updated. Rows the CSV lacks are listed and kept,
  unless `-prune` is given. It prints what it did and never deletes silently.
  It refuses unknown columns, naming the known ones.
- **xlsx** is the same table in a workbook: a file name ending `.xlsx` on
  `export -o` and on `import`. It goes through the CSV path, so the columns,
  merge, `-prune`, lost comments and the atomic write are the same code. The
  reader (`internal/xlsxtab`, standard library only) takes the sheet named
  `io`, else the first, and refuses merged cells, a formula with no saved
  value, an error cell and a date cell, naming the cell; a number cell becomes
  its text (`5`, not `5.0`).

## 9. The plant

Every signal hangs off a `plant.yaml` equipment id. The plant's rules change in
two places (internal/plant/plant.go:267 and :276).

`internal/plant` stays a leaf that cannot see the list. So the manifest passes
`Check` the set of **signalled ids**: the equipment the list gives at least one
signal. Then:

- **Exactly one of tag/device** (:267). A signalled equipment may have neither.
  Neither, with no signal, is still an error.
- **A tag needs a type** (:276). Signal-only equipment needs no asset type. Its
  generated asset page (slice 3c) is made from its signals:
  `internal/assetpages` is handed them by the manifest, as it is handed
  device rows. Every signal is a reading, outputs included; an operator
  button on a tag the program writes would just be overwritten. If
  signal-only equipment names a type anyway:
  - each `{tag}` entry in the type is an error, since there is no tag to expand;
  - the type's other parts (`component`, `ports`, `class`) are used.
- Both callers of `plant.Check` pass the signalled ids: the manifest, and
  `naut hmi scheme` (cmd/naut/schemecmd.go:55). Neither then fails on
  signal-only equipment.
- **Panel signals** (E-stop, control power healthy) get a plant row of their
  own, type `Panel` or none.
- **Spares** need no equipment.

## 10. How it relates to what exists

- **`tags:` and tag files** keep every tag that is not field I/O (setpoints,
  state). A tag declared in both places is IO005.
- **`devices:` rows, profiles and wiring** keep their own bindings. A row may
  list one of their members (§3.3). Profiles stay the place for a device's
  register map when several projects share it. A one-off device can live in
  the list as a networked-device module.
- **The Modbus device map** (`naut modbus import`) keeps working. The list
  replaces it where names matter, because the list binds names directly.
- **Importers** are unchanged in slices 1–3. In slice 4, `naut logix import`,
  `naut plcnext import` and `naut optommp import` gain `--io-list`. They write
  modules and rows instead of a tag file and a manifest, since they already
  know module and channel.
- **`naut tags import-csv`** stays, for non-I/O tags.
- **AGENTS.md** gains an `agents/io.md` section telling the agent to:
  - read the I/O from the drawing into `io.yaml`, citing each row's sheet in
    `doc:`;
  - never invent a channel, and mark what it could not read
    `unverified: true`;
  - give `fail:` only as the drawing states it;
  - run `naut check`.

## 11. `naut checkout init`

When a list exists, `init` writes one checkout row per non-spare signal, from
the list rather than from the tags:

| Checkout field | Comes from |
|---|---|
| `kind` | the row |
| `address` | `at`, plus the alias when there is one |
| `equipment` | the signal |
| `area` | the plant |
| `desc` | the row |
| expected readings (AI/AO) | the range: low, mid and high |

Rows bound elsewhere are listed too; today struct members are skipped. An IO020
row's line says "recorded, not enforced". Without a list, `init` works as it
does today.

## 12. Lift-station

The done criterion: the field build drops `field_map.st` and is driven by the
list.

**`plant.yaml`.** Area Station. Equipment `WetWell` (class Tank), and `P101` and
`P102` (CentrifugalPump). All three are signal-only (§9).

**`io.yaml`.** 20 signals in all:

- Module `RIO`: the 8 points, as groups `DI` and `AI`.
- Modules `P101` and `P102`: networked devices with 6 rows each (Running,
  VfdFault, SpeedHz, Amps, RunCmd, SpeedCmd). The module ids keep today's
  source ids, so `P101__Online` and the like keep their names.
- The status words (`P10x_Status`) are read by nothing and are dropped.
- Tag names come out as today: `LIT101_Level`, `LSHH101`, … by `tag:`;
  `P101_Running`, … by the default.
- `SpeedHz` and `Amps` are networked telemetry (IO010 does not count them), and
  are scale-only (§4).

**`field.yaml`.**

- Names `io-list: io.yaml`.
- Drops the `field_map.st` task, the 8 hand-declared tags, `tags/modbus.yaml`,
  `modbus_manifest.yaml` and `devices.yaml` (the device map).
- Gains the `equipment:` keys on its alarms that the bench already has.

**`nautilus.yaml` (bench).**

- Names `io-list: { file: io.yaml, bind: false }` and drops its 20
  hand-declared process-value and command tags.
- `init` is per row and shared by both builds. The bench starts the wet well at
  20 % and the field at 0. So the row says 0.0, and `sim.st` sets its own
  starting level on its first scan.

**Other files that follow:**

- `seed.json`: its `RIO_*` keys become the list's names.
- The `naut modbus serve --manifest` stand-in (README, `field.yaml` header)
  uses `naut io render -modbus RIO` (and `P101`, `P102`).
- `hmi/tests/config-modbus.test.ts:107` drops lift-station from its list,
  since a vitest cannot run `naut io render`. bin-fill stays in it.
- `playground/dev/projects/lift-station.json`, `examples/README.md`,
  `docs/design/modbus.md` and `docs/design/examples-dogfood.md` (the
  `field_map.st` finding, now closed) are updated.

**Acceptance.**

- `lift-station_test.yaml` passes on the bench build. It is the slice's
  acceptance test, and it is run before the PR; it is not assumed. The file suspends `sim` by
  default (`suspend: [sim]`), so most tests start from the row's 0.0, not the
  sim's 20 %. Expect to edit tests that relied on 20.
- A field check test asserts that the derived Modbus bindings equal today's
  `modbus_manifest.yaml` rows for the 20 kept points: same sources and
  addresses, the 8 RIO tags under their canonical names in place of `RIO_*`.

## 13. Requirement IDs (for part 3 and the eval)

The plant-sized eval narratives (#1707) number their requirements. The
requirements file ([requirements.md](requirements.md), `naut check` REQ001 to
REQ008) uses the same shape, so tests written in it carry over. Part 3 added no
area scoping: the area is a field, not part of the ID (requirements.md §2).

- The shape is **`R<n>` or `R<n>.<m>`** (`R3`, `R3.2`).
- An ID is unique in a project.
- It is assigned once and never renumbered or reused; a dropped requirement
  leaves a gap.
- An ID names a requirement, not a position in a document, even though a
  narrative lists them in order.

## 14. Decisions

From naut-lead on the headline, 2026-12-03:

- **a.** YAML is the source, with a CSV round trip. xlsx is a later slice, and
  the lead is asking James whether it is needed sooner.
- **b.** The naming default plus a `tag:` override (§2). The default narrowed
  after review (§18, finding 3).
- **c.** The bench build names the list too, with bindings off (§3.5), so the
  station's I/O is declared once. The switch is one key and is in slice 1.
- `fail:` must never look enforced when it is not: IO020, IO021, and "recorded,
  not enforced" in render and checkout (§5).
- Requirement IDs use the shape part 3 will use (§13).

## 15. Context map

A new context, **I/O list**: a published language, like the plant model.

- **`internal/iolist`** holds the format and its own rules: module ids,
  channels, groups, duplicate channels, the scaling forms and unknown keys. It
  is a leaf (standard library and YAML only) and knows neither the plant, the
  tags nor the drivers.
- **`iobind`** derives what a list means. It is handed resolved inputs, never
  the manifest or `internal/plant`: the rows, the set of declared tag names,
  the driver and target names, and `bind`. It builds in two halves:
  - The tag declarations and aliases have no build tag. The playground
    (`cmd/naut-wasm`) bundles lift-station's bench build and must derive its
    tags under js.
  - The driver-manifest additions are `!js`, as `devbind/modbus.go` and
    `wirebind/modbus.go` are. This half may import the drivers' manifest
    packages and `wirebind`.
  - It never imports `runtime`, `server`, `alarm` or `acceptance`, and field
    drivers never import it.
- **The manifest** (`internal/project`) reads `io-list:`. It resolves signals
  against the plant, tags, `devices:` rows, wiring and programs, passes the
  plant its signalled ids (§9), and runs §6.
- **The CLI** has `naut io render|export|import` and `naut checkout init`.
- **Glossary rows:**
  - **Module.** Go: a Go module. PLCnext and EPIC manifests: a card in a slot.
    I/O list: anything a row is wired to (a card, a rack or a networked device).
  - **Signal.** I/O list: one row, `equipment.name`. Elsewhere not a term.
  - **Channel** already means a CIP connection (`channels:`). In the I/O list it
    is a point on a module. Say "I/O channel" when both are in play.

The map changes before the code (AGENTS.md).

## 16. Slices

Each slice is one PR off main, landed before the next is branched.

1. **1a.** Context-map rows; `internal/iolist`; `iobind` for Modbus modules
   (groups and networked devices) and scalar rows; `io-list:` in the manifest
   and schema; `bind: false` with IO009; IO001–IO009; `naut io render`
   (including `-modbus`).
   As built (naut-lead rulings, 2026-12-03):
   - The plant rule (§9) moved into 1a, so that an agent can use 1a on its
     own: signal-only equipment passes `plant.Check`, gets no asset page,
     and a plant of only such equipment is no HMI to build.
   - Rows bound elsewhere (`at: X.POINT` on a `devices:` row or a wiring
     instance) and vendor rack cards are refused with a plain "arrives in
     slice 3" error naming the row and the column, not with an IO ID. So
     IO007, IO003's profile/wiring half, IO002's device-point half and
     IO009's target half cannot fire before slice 3.
   - The list declares no companion tags. A module is a Modbus source, so
     the driver delivers `<id>__Online` and `<id>__Outages`, as it does for
     a manifest file's sources; a program that reads one declares it in
     `tags:`. With bindings off, there are no companions.
   - A channel lands at `base + (ch - first)` times its format's width in
     registers, so a `float32` group takes two registers a channel.
   - An AI/AO on a networked device may give no scaling form: its format
     says what it delivers (a `float32` register in engineering units).
     A Modbus channel AI/AO with no form is IO006.
   - DO/AO rows bind writable with read-back (polled), as lift-station's
     manifest does today, not write-only as a wiring `to:` member does.
   - Fable review (2026-12-03): every number in the list is decimal only
     (IO003), a signal is one row, `scale: 0` is IO006, and a live I/O apply
     refuses an I/O list edit (check `io-list`), as it refuses a wiring
     edit: the list is applied by a restart.
   - The driver columns a row may carry are the list's own table (iobind,
     no build tag), pinned by a test to wirebind's, so an invented column
     is refused on the bench and in the playground too.
2. **1b.** Lift-station (§12, with every file listed there); IO010, IO012,
   IO020 and IO021; `agents/io.md`; a JSON schema for `io.yaml`.
   As built (naut-lead rulings, 2026-12-04):
   - IO021 is a table in `iobind` (`FailVerdict`): Modbus records, and the
     PLCnext output watchdog enforces `off` and the raw zero and
     contradicts the rest. A list binds Modbus modules only until slice 5,
     so IO021 cannot fire from a project before then; a unit test holds
     the table.
   - IO010 counts a program's binding, an alarm's tag, any identifier in a
     mimic or scene file, and an asset type's expanded templates. A bench
     input the list declares as state is not also the generic "state no
     program binds" warning: IO010 is its rule.
   - `check.disable` takes IO010 and IO012 and refuses IO020 with "silenced
     on its row"; the manifest schema's enum carries the two.
   - `naut io render` takes `-m <manifest>`, and `-modbus` takes several
     modules or `all`, since `naut modbus serve` takes one manifest. The
     file it writes spells a bit table's format `bool` and says it comes
     from the list.
   - Lift-station: `BothUnavail` gains `equipment: WetWell` (taking the
     well out of service for a clean-out silences it, with the well's
     level alarms, which are on WetWell already), since naming `plant:`
     warns on an alarm equipment the plant does not have. An alarm
     behaviour change in the example, OK'd by naut-lead.
   - The lift-station acceptance suite passed on the bench build with no
     test edited: the tests that suspend the sim give the level they need.
3. Rows bound elsewhere (§3.3); `naut checkout init` from the list; Logix rack
   aliases and IO009's target half; signal-only asset pages (§9), with the
   context-map row for `internal/assetpages` taking signals.
   `naut io render` prints a row's redundancy takeover-hold beside its
   `fail:` (§5); left out of 1b (naut-lead, 2026-12-04).
   Split into three PRs (naut-lead, 2026-12-04): **3a** rows bound
   elsewhere and the takeover hold in render; **3b** Logix rack rows and
   IO009's target half (Fable reviews it); **3c** signal-only asset pages
   and `naut checkout init` from the list. As built in 3a:
   - The manifest hands `iobind` each `at: X.PATH` resolved (`Env.Member`):
     what X is, the member's path, the tag a program reads it by and the
     one it writes it through, its type and the driver behind it. A
     `devices:` point is read by its member and, when writable, written
     through its command (`DevicePoints.Command`, so members mode gives
     `Cmd.<point>`); a point the master owns is not writable. A wiring
     `from:` is read, `to:` written, `both:` either. Memory, expr and
     retained members and a profile's derived points are IO003, not field
     I/O.
   - The kind comes from the member when the row gives none: an output
     when the point is written, else an input; DI/DO when it is BOOL. A
     writable point's read-back is its command's signal, so two rows on one
     point or member are IO004 (naut-lead ruling 5).
   - What binds the point scales it: `raw:`, `scale:` and `offset:` on such
     a row are IO006, and `range:` alone is the engineering range. A
     `tag:` may be the dotted member path, on this row only.
   - `fail:` is held to the driver behind the device or the wiring, with
     bindings on or off, since the list does not bind it (ruling 2).
   - `naut io render` lists the rows bound elsewhere and what binds them,
     and prints an output's `redundancy.takeover-hold.safe` beside its
     `fail:`, on a row with either. `naut check`'s line counts the rows
     bound elsewhere.

   As built in 3b (naut-lead rulings, 2026-12-04):
   - A rack card is a module with `alias:` (with `{ch}`), `kind:` and
     `channels:`, and no `driver:`, `groups:` or connection keys. Its
     channels are numbered from 0 and a row is `at: CARD.N`; `CARD.DI2` is
     refused with a hint. `slot:`, when given, must be the slot the alias
     names (`iolist.RackSlot`, pinned to the writer's `RackPoint` by a
     test). `part:` is free text until a catalog checks it.
   - The card's module configuration scales an analog channel: `range:`
     alone is recorded; `raw:`, `scale:`, `offset:` are IO006. An analog
     is REAL unless the row gives a type (INT for raw counts).
   - The row's tag carries the alias (`TagConfig.Alias`), and the one
     builder of the writer's aliases (`manifestAliases`) reads the
     manifest's tags, so `naut logix write`, deploy, serve and test all
     get it.
   - IO009 (ruling Q1): a bound rack row with no `target.logix`, at the
     card; `bind: false` with `target.logix` and a rack row, at the
     manifest. `bind: false` with no `target.logix` is the bench sharing
     the field's list, and is allowed.
   - A card's `fail:` is IO020 naming the card, with bindings on or off;
     never IO021, since nautilus drives no card.
   - `logix/io-module` (ruling Q2): `naut check --target logix` ran no
     hardware rule before, and passed an alias the write refused. The
     writer's rule is now one exported function (`writer.AliasProblems`)
     over every alias of the project, called by the write and by check:
     a list row is reported at its `io.yaml` row, a hand-written alias at
     the manifest. With no `hardware:`, both refuse a rack alias.
   - A list's module bound to a driver is refused on a vendor target by
     `WiredOnTarget` (ruling Q3), as a wired instance is: nothing on the
     controller would fill its tags.
   - Fable review (2026-12-04): an input card's alias addresses its input
     image (`:I`), an output card's its output image (`:O`) (IO003 at the
     card, with the corrected alias). One point, one tag: a rack row whose
     alias another row or a hand-written `alias:` already names is IO004
     at the row, and two hand-written aliases on one rack point are
     `logix/alias-shared` in `writer.AliasProblems`, so check and write
     agree. Every program of a project is written with the project's
     aliases and hardware, not only the task's. `WiredOnTarget` refuses
     rack rows with bindings off on Logix (the bench's manifest) and rack
     rows on Siemens.
   - Not checked yet: a card's `channels:` against its catalog entry
     (`channels: 64` on a 16-channel card writes `Local:1:I.Data.40`).
     It waits for the module catalog (part 6).
   - Fold-ins: a `fail:` that does not fit its kind is IO003 at both sites,
     and `iolist.Rules` is the one table of IO IDs that allow:,
     `check.disable`, the schema test and the pinned ID list read.

   As built in 3c (naut-lead rulings, 2026-12-04):
   - `assetpages.For` takes the list's signals as its own
     `assetpages.Signal` rows, built by one function
     (`Project.AssetSignals`) that the CLI and the playground both call;
     the context map's `internal/assetpages` row says so, and a deps rule
     keeps it off the manifest and the list.
   - Only equipment with neither tag nor device gets the new page; tagged
     and device pages are unchanged. A reading is the row's tag: On/Off for
     DI/DO; unit, the range as min/max, and one decimal (none on an
     integer type) for AI/AO. Its label is `desc:`, else the signal's name.
     A row bound elsewhere shows what the field delivers: a writable
     device point's read-back, and a wiring `to:` member, which nothing
     reads, its command. No commands, setpoints or trend.
   - `HMIPlant` counts signalled equipment, so a plant of only signal-only
     equipment is an HMI to build: this reverses 1a's ruling, now that the
     page exists. The pages feed only a generated screen (a project with no
     app and no mimic), so lift-station, whose screen is its hand-built
     app, looks the same on the bench and in the playground.
   - `naut checkout init` with a list writes one point per non-spare row
     first, in the list's order, then, as without a list, the input and
     output tags the list does not declare. The point is the row's tag (an
     output's is what the program writes, so a force drives the row's own
     point: a device command, a wiring `to:` member, never a read-back);
     device is the module (or X of a row bound elsewhere); address is
     `at:`, then the alias; `expect` gives an analog's range at low, mid
     and high (with its raw values), and an IO020 row's "recorded, not
     enforced by nautilus" with its `allow:` reason. `equipment` keeps its
     meaning without a list, the equipment of an alarm on the tag (or
     empty): the force interlock takes it out of service, and a plant id
     that holds no alarm cannot be. The list's equipment shows in
     `plant-area` and in `desc` (the signal's name, then its `desc:`). A
     row at a whole struct or array (bound elsewhere, `kind:` given) is not
     one I/O point and is left out, reported like a struct tag.
   - `checkout.Point` keeps `area` (the auth area) and gains `plant-area`
     (omitempty, so an older sheet's hash is unchanged). Progress by area
     groups by the auth area when any point has one, else by the plant
     area, for the whole sheet, so one grouping never mixes the two. The
     CSV export has its own `plant_area` column, the last, so a reader
     that reads the earlier columns by position is unchanged.
   - `naut check`'s checkout rule took a force on a wiring `to:` member,
     or a members-mode device command, for a force on an input: only a
     declared output's root counted. A force on such a member counts as a
     write and goes out, so it is accepted now. Two such members are still
     refused, each with its own reason: a `both:` member, whose force is
     the logic's view and is never sent, and an `event:` command (a wiring
     member, or a members-mode device command of an `event:` profile
     point), whose forced value at its baseline sends nothing. init writes
     an output row bound to one as observed, saying why in `expect`, and
     check does not warn on it.
   - `naut check` builds a screen naut generates whole (plant pages, no
     app, no mimic) but no longer renders it (naut-lead fold-in): the
     render skips `/assets/[id]`, where a project's readings, units and
     ranges are, and the rest is the kit's layout, so it cost the agent
     loop ~40 s a check to report what nobody could fix (agents/io.md's
     example: 41.6 s to 3.5 s).
   - Later fold-in, no issue: `naut hmi scheme` gives signal-only
     equipment no panel yet.
   - Later, no issue: an IO-Link port's command (`Master.Cmd.PortN_x`) may
     not exist as init names it; check refuses that sheet, so it fails
     safe.
4. `naut io export`/`import` (CSV); the list as an eval input (#1707 task 3b).

   As built in 4a (the CSV round trip; naut-lead rulings, 2026-12-04):
   - The code is in `internal/iolist` (`csv.go`; stdlib and YAML only), the
     commands in `cmd/naut/iocsv.go`. Columns are the signal keys then the
     driver's address columns (`iolist.CSVColumns`). A cell of a text key is
     verbatim; any other is YAML. An empty cell is the key not given.
   - Import edits the document in place, so a person's comments survive. A
     changed row is replaced where it stands, a new row appended, a pruned
     row cut (every comment stays where it is: an orphaned heading is
     harmless, a lost one is not), and a row it does not
     touch keeps its bytes. That is spliced into the original text when
     every touched row is a one-line flow mapping (the shape the guide
     teaches); a block-style row falls back to re-encoding the document
     (comments kept, formatting may change).
   - The summary lists each changed field old -> new and marks `rebinds`
     (at, kind, tag, type, a driver column), `rescales` (range, raw, scale,
     offset), and the fail state and first value. `-dry-run` prints it and
     writes nothing.
   - After merging, import loads the result through `project.ReadManifest`
     (the io-list half of check: decode, the list's rules, resolve; IO002
     catches an `at:` naming no module) and writes nothing unless it loads.
     The rules that need the whole project (IO010, IO012, IO020, IO021) run
     in `naut check`, which import tells the user to run.
   - A comment the merge cannot keep (a pruned row's own trailing comment,
     or one the re-encode fallback drops) is listed in the summary as
     `comment lost: # ...`. The write is a temporary file beside io.yaml,
     renamed over it with the original's mode.
   - Modules are exported (`-modules`) for reading and not imported.
5. Importers write rows (`--io-list`); EPIC and PLCnext modules; Siemens
   `%I`/`%Q` addresses; member rows on plain structs if §3.2's check holds;
   packed-bit DI groups; xlsx if James wants it.

## 17. Not decided here

- Rendering the list as a document (part 5).
- Module catalogs beyond those that exist (part 6).
- Analog alarm limits on a row (H/HH/L/LL). They belong to the requirements
  file (part 3) or `alarms:`, not to the wiring of a signal. A list that
  carries them is imported into those.

## 18. Review 1 (Fable, 2026-12-03): what changed

1. Bench claim. The mechanism is named in §3.5: `naut test` holds a given
   input, so with bindings off the list declares inputs as `state`. The bench
   tests are the slice's acceptance test (§12).
2. `bind: false` in a field build is now IO009. A module's `driver:` is not
   resolved when bindings are off.
3. The `wire:` rule was inverted. Member rows on plain structs are out
   (§3.2). Rows on wired or device members are listed and checked, not bound
   (§3.3). The naming default narrowed (§2).
4. IO004 is defined on (endpoint, table, address, bit) and on writes, using
   `wirebind.MergeModbus`. The `modbusManifest` gate is extended (§3.1).
5. The plant leaf is handed the signalled ids. The type rule and `{tag}` are
   defined (§9).
6. A PLCnext contradiction is IO021. IO020 is not project-disableable.
   Takeover hold is independent (§5).
7. IO010 counts HMI and alarm readers, skips networked telemetry and has
   `monitor:`. IO011 was dropped (a spare has no tag).
8. `kind` is required on networked rows, and `type` comes from `format`.
   `writable` is gone. The scaling forms are defined (§4).
9. The lift-station misses are listed (§12).
10. `iobind` is split for js and takes resolved names (§15).
11. Naming cases are covered, and names compare by `NameKey` (§2).
12. Slice 1 is split into 1a and 1b (§16).

Nits: the §1 reference is fixed, the key is spelled `scan-class`, and packed-bit
DI is noted (§1.1).

### Re-check (Fable, 2026-12-03)

No blockers remained. These points are folded in:

- IO009 fires on any non-`memory` field driver under `bind: false`, and on
  `bind: false` with `target.logix` and rack rows.
- IO004 is new code over one module's rows; the endpoint rule covers clashes
  between contributors.
- A DO/AO on a device point takes its command tag.
- Signal-only asset pages are deferred to slice 3, with outputs shown as
  readings. Both `plant.Check` callers get the signalled ids.
- IO010 is defined by reference. Outputs keep the existing unbound-output
  warning.
- §12 notes the vitest and the suspended sim.
