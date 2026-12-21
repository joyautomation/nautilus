---
title: The I/O list
description: List every field signal once in io.yaml, with the module it is wired to and the tag programs read; nautilus declares the tags and binds them to the driver.
---

:::note[Not in a release yet]
The I/O list is on `main` and ships in v0.24. The v0.23 releases (v0.23.0, v0.23.1) do not have it, and neither do the VS Code extension and CLI you install today. Build `naut` from `main` to try it.
:::

An **I/O list** is the table every control project starts from: one row per
field signal, saying what it is, which module and channel it is wired to,
and its range. In nautilus it is a file, `io.yaml`, and it does the work as
well as describing it. Each row declares the tag programs read, and in a
field build it binds that tag to the driver. The same list serves the bench
build, with nothing bound.

`examples/lift-station` is the worked example: 20 signals on a remote-I/O
rack and two VFDs, over Modbus TCP.

## The file

```yaml
modules:
  # A remote-I/O rack: its channel groups map a channel number to an address.
  - id: RIO
    driver: modbus
    endpoint: 192.168.20.20
    unit-id: 3
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
  # A networked device: no groups, so each row gives its own register.
  - { id: P101, driver: modbus, endpoint: 192.168.20.11, unit-id: 1 }

signals:
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 100], unit: "%", instrument: LIT-101, doc: "IO-01 sh.3" }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0, doc: "IO-01 sh.3" }
  - { signal: P101.Running, kind: DI, at: P101, table: holding, address: 2000, format: "bit:0" }
  - { signal: P101.RunCmd, kind: DO, at: P101, table: holding, address: 2100, format: "bit:0" }
  - { at: RIO.DI1, spare: true }
```

The manifest names it once:

```yaml
plant: plant.yaml
io-list: io.yaml                          # a field build: every row is bound
io-list: { file: io.yaml, bind: false }   # a bench: declared, nothing bound
```

### Modules

A module is what a row is wired to. Each one is a Modbus source, and its `id`
is the source's id, so the driver's companion tags are `RIO__Online` and
`RIO__Outages`, as for a manifest file's sources. A program that reads one
declares it in `tags:`.

- `driver:` names a `drivers:` entry, or the type `modbus` when the project
  has one Modbus driver (one is added if it has none).
- `endpoint:` and `unit-id:` are the connection, as on a `devices:` row.
- `groups:` gives the channels of each kind (`DI`, `DO`, `AI`, `AO`): how
  many (`channels`), the number printed on the first (`first`, default 0),
  the address of the first (`base`, default 0), the table and format, and
  for analogs the raw range. Channel `n` lands at `base + (n - first)` times
  the format's width, so a `float32` group takes two registers a channel.
- A module with no groups is a networked device. Its rows give `kind:` and
  the register columns (`table`, `address`, `format`, `scan-class`,
  `rewrite`) themselves.

### Signals

- `signal:` is `<equipment>.<name>`, and the equipment is an id in
  `plant.yaml`. Equipment that has only signals (no tag, no device) is
  allowed. Its generated asset page shows each of its signals as a reading,
  outputs included: what the program commands is shown, never offered as a
  button the program would overwrite.
- The tag is `<equipment>_<name>` (`P101_Running`). `tag:` gives another
  name, for one the drawing already carries (`LIT101_Level`). There is no
  rename step: the binding attaches to that name.
- A tag is declared once. One the list declares cannot also be in `tags:`, a
  tag file, a device or a wiring instance (IO005).
- An input row is `role: input` and an output row `role: output`; DO and AO
  rows bind writable, with read-back.
- An analog gives `range:` with a raw range (on the row or its group), or
  `scale:`/`offset:` for a register already in engineering units. Not both.
- `at:` may name a point of a `devices:` row or a member of a wiring
  instance instead of a module (see below).
- `doc:` says where the row was read; `unverified: true` marks one that was
  not found in a document. `instrument:` is the ISA tag number.
- `monitor: true` marks an input only people read. `spare: true` marks a
  channel left unused on purpose.

Every number in the file is decimal: YAML reads `010` as 8, so a leading
zero, `0x`, `0o`, `0b` or `_` is refused.

## Rows bound elsewhere

A signal a `devices:` row or a wiring instance already binds is listed with
`at:` naming its point or member, so the list stays the one table of the
station's signals:

```yaml
- { signal: P101.Speed, at: P101.Reference1, range: [0, 60], unit: Hz, doc: "IO-02 sh.1" }
- { signal: Line1.Running, at: Line1.Motor.Running }
```

- The device or the wiring keeps its binding. The row declares no tag and
  adds no binding; it is listed for people, checkout and the documents.
- The tag is the one a program uses. An input reads the member
  (`P101.Current`). An output writes the point's command tag (`P101_Reference1`,
  or `P101.Cmd.Reference1` with `device-commands: members`), or the wiring
  `to:`/`both:` member. `tag:` may repeat that name, and any other is IO007.
- The kind comes from the member when the row gives none: an output when the
  point is written, else an input, and a DI or DO when it is BOOL. A writable
  point's read-back is the same signal as its command, so a second row on
  the point is IO004.
- `naut check` holds the row to the member: it must exist (IO002), be read
  for an input and written for an output, and have the row's `type:`
  (IO003). A `memory:` or `expr:` member, or a profile's derived point, is
  not field I/O.
- What binds the point scales it, so the row gives no `raw:`, `scale:` or
  `offset:` (IO006). `range:` alone records the engineering range.
- A `fail:` on such a row is held to the driver behind the device or the
  wiring, with bindings on or off.

## Logix rack cards

On a project deployed to an Allen-Bradley Logix controller (`target.logix`),
a card in the controller's rack is a module with `alias:` and no `driver:`:

```yaml
modules:
  - { id: DI1, part: 1756-IB16, slot: 1, kind: DI, channels: 16, alias: "Local:1:I.Data.{ch}" }
  - { id: AI5, part: 1756-IF8, slot: 5, kind: AI, channels: 8, alias: "Local:5:I.Ch{ch}Data" }
signals:
  - { signal: Mixer.Running, at: DI1.2, doc: "IO-03 sh.2" }
  - { signal: Mixer.Level, at: AI5.0, range: [0, 100], unit: "%", doc: "IO-03 sh.4" }
```

- A card is one kind of channel (`kind:`), numbered from 0 (`channels:`),
  so a row's `at:` is the card and the channel number: `DI1.2`.
- Each row's tag is written by the Logix writer as an alias tag of the
  card's channel, the `alias:` with `{ch}` filled in (`Local:1:I.Data.2`).
  No driver binds it, and `naut io render` lists the aliases.
- `slot:`, when given, must be the slot the alias names. `part:` is the
  catalog number, as free text for now.
- An input card's alias addresses the module's input image (`:I`), an
  output card's its output image (`:O`).
- One point, one tag: a row whose alias another row or a tag's `alias:`
  already names is IO004, and two tags with one alias are
  `logix/alias-shared`.
- The card's module configuration (its properties in Logix Designer) scales
  an analog channel, so a row gives `range:` alone, as the engineering
  range, and never `raw:`, `scale:` or `offset:` (IO006). An analog is
  `REAL` unless the row gives `type:` (`INT` for raw counts).
- `naut check --target logix` and `naut logix write` hold each alias to the
  hardware configuration (`target.logix.hardware`) with one rule,
  `logix/io-module`: an alias of a slot the rack does not have is an error
  at its `io.yaml` row.
- A list's Modbus module is not carried to the controller, so on a Logix
  target it is refused, as a wired instance is.

## Bench and field

A field build binds the list. A bench build, on the memory driver with a
simulation task, names the same list with `bind: false`. Every tag is still
declared, and inputs are declared `role: state` so the simulation can write
them. `naut test` holds an input at its given value every scan, so a
program could not drive one under test.

`bind: false` is refused in a manifest that configures any field driver
other than `memory` (IO009), so it cannot ship to the field by mistake.

A list with rack cards works the same way. The Logix build binds it and
names `target.logix`; the bench names neither, and declares the rack rows
as plain tags (inputs as state) for the simulation. A bound rack row with no
`target.logix`, or `bind: false` with `target.logix` and rack rows, is
IO009, and a Logix build of the bench's manifest (`naut check --target
logix`, `naut logix write`) is refused, since it carries no aliases.

## Fail state

`fail:` is what a signal does when its I/O is lost: `off`, `on` or `hold`
on a DO, `hold` or a value on an AO, and the value the program should see
on a DI or AI. It is a safety statement, so nautilus never presents it as
enforced when it is not.

The Modbus driver writes nothing when a device stops answering; the device's
or module's own configuration decides. So every `fail:` on a Modbus module
is a warning, IO020: recorded, not enforced. Once you have set the behaviour
in the device, say where on the row:

```yaml
- { signal: P101.RunCmd, kind: DO, at: P101, table: holding, address: 2100, format: "bit:0",
    fail: "off", allow: { IO020: "drive comm-loss action = stop, param F-123" } }
```

A rack card's `fail:` is recorded too: the card's own configuration in the
controller (an output card's fault and program mode states) decides, and
IO020 names the card.

IO020 is silenced only on its row, never in `check.disable`. A `fail:` that
the driver's own behaviour contradicts is an error, IO021; it applies once
modules on drivers that act on loss (PLCnext) join the list.

## Checks

`naut check` holds the list to these rules. Errors are never silenced. A
warning is silenced on its row with `allow: { IO0xx: "reason" }`, and IO010
and IO012 may also be listed in `check.disable`.

| ID | Kind | Rule |
|---|---|---|
| IO001 | error | the signal's equipment is not a plant id, or the manifest names no `plant:` |
| IO002 | error | `at:` names no module, channel, device point or wiring member |
| IO003 | error | the kind, type or `fail:` does not fit the channel, the card, the register or the member; a networked row with no `kind:`; a number not in decimal; a rack card's alias with no `{ch}`, or a slot the alias does not name |
| IO004 | error | two rows on one register or bit of a module where either writes; one channel, device point or wiring member used twice |
| IO005 | error | a tag declared twice |
| IO006 | error | an analog with no scaling form, or with two; `scale: 0`; `raw:`, `scale:` or `offset:` on a row bound elsewhere or on a rack card's row |
| IO007 | error | a row bound elsewhere whose `tag:` is not the name a program uses for the member |
| IO008 | error | a module key the driver does not take; a module id that is also a device or wiring instance; a driver that does not resolve; `driver:` or connection keys on a rack card |
| IO009 | error | `bind: false` in a build with a field driver; a bound rack row with no `target.logix`; `bind: false` with `target.logix` and rack rows |
| IO010 | warning | a wired input that nothing reads: no program, alarm, screen or asset type names it. Networked devices' inputs are telemetry and do not count |
| IO012 | warning | an `unverified: true` row |
| IO020 | warning | a `fail:` recorded, not enforced |
| IO021 | error | a `fail:` the driver contradicts |

An unknown key anywhere in the file is an error with a did-you-mean.

## What it derives

```sh
naut io render                       # the manifest's list: tags, bindings, fail states
naut io render -m field.yaml         # another manifest's
naut io render -m field.yaml -modbus all -o /tmp/modbus.yaml
naut modbus serve --manifest /tmp/modbus.yaml --values seed.json
```

`naut io render` prints the tag each row declares and its role, each
module's source and the binding each row adds, each rack row's alias, the
rows bound elsewhere and
what binds them, and for each `fail:` whether anything enforces it. Beside
it is an output's `redundancy.takeover-hold.safe` value: that is what the
output gets during a redundancy takeover, `fail:` is what it does when its I/O
is lost, and neither implies the other. Nothing is written to the project: the tags and
bindings are derived at load, every time. `-modbus` writes the named modules
(`RIO`, `RIO,P101`, or `all`) as one Modbus manifest, for `naut modbus
serve` to stand in for the devices.

An edit to `io.yaml` is applied by a restart, not by a live I/O apply.

## CSV round trip

`io.yaml` is the source. A spreadsheet is for people who edit a table:

```sh
naut io export -o io-list.csv            # one row per signal, one column per key
naut io export -o io-list.csv -modules modules.csv   # the modules too, for reading
naut io import -dry-run io-list.csv      # what would change, nothing written
naut io import io-list.csv               # merge it into io.yaml
```

Engineers who swap lists as Excel files can use a name ending `.xlsx` in
place of the CSV, on both commands (`naut io export -o io-list.xlsx`,
`naut io import io-list.xlsx`). It is the same table and the same merge: the
columns, `-prune`, `comment lost` and the dry run behave as for CSV. Import
reads the sheet named `io`, else the first one, and says which others it
ignored. People edit these files, so reordered columns, blank rows and a number
typed into a text column (`42` in `desc`) are fine. It refuses what it cannot
read faithfully, naming the cell: merged cells, a formula with no saved value
(open the file, save it, import again), an error value, or a date. Format
those cells as text.

Comments in the YAML do not survive into the CSV. Import merges by `signal`
(by `at` for a spare): new rows are added, changed rows are edited in place,
so the file's comments stay, and untouched rows keep their bytes. A row the
CSV lacks is listed and kept; `-prune` removes it and leaves every comment
where it is. A comment import cannot keep (a pruned row's own trailing
comment) is listed as `comment lost`. Flags go before the file name. A column the CSV lacks
leaves its keys alone; an empty cell removes that key from the row. A column
that is not a row key is an error naming the keys. A cell of `range`,
`raw`, `scale`, `offset`, `init`, `fail`, `monitor`, `unverified`, `spare`
or `allow` is YAML (`[0, 100]`, `{ IO010: "why" }`); the others are text.

A change to `at`, `kind`, `tag`, `type` or a driver's address column
rebinds a signal, and one to `range`, `raw`, `scale` or `offset` rescales it,
on the next deploy. The summary lists each changed row with the old and new
value of every changed field and marks those two kinds, so read it, or run
`-dry-run`, before you commit. After writing, import loads the merged list as
the manifest does (a row at a module that does not exist is IO002) and
writes nothing unless it loads; `naut check` then runs the rules that need
the whole project (IO010, IO012, IO020, IO021).

## The I/O checkout

With a list, [`naut checkout init`](/guides/checkout/) writes the sheet from
its rows: one point per signal (spares left out), in the list's order, with
the row's kind, its module and `at:` (and alias), its equipment's plant
area, and an analog's range at low, mid and high. A row whose `fail:` is
recorded, not enforced (IO020) says so on its point, so the person checking
it tests the loss behaviour in the device's own configuration. An output's
point is what the program writes: forcing it during the checkout drives the
row's own point, a device's command or a wiring `to:` member included. An
output whose force is never sent (a `both:` member, an `event:` command) is
observed instead, and a row at a whole struct or array is left out.

## Not yet

- A row cannot bind a member of a struct tag. Write each signal as its own
  tag, or use [struct wiring](/guides/struct-wiring/) for a struct.
- A module catalog that checks a card's `part:`, and Siemens `%I`/`%Q`
  addresses, come later.
- Modules on drivers other than Modbus, and an xlsx round trip, come later.
