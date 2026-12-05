## The I/O list (`io.yaml`)

`io.yaml` lists every field signal once: the module or device it is wired
to, the tag programs read, its range, and where the row came from. The
manifest names it: `io-list: io.yaml` binds each row to its driver (a field
build); `io-list: { file: io.yaml, bind: false }` declares the same tags and
binds none (a bench, where a sim task writes the inputs, declared as state).

```yaml
modules:
  - id: RIO
    driver: modbus
    endpoint: 192.168.20.20
    unit-id: 3
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
  - { id: P101, driver: modbus, endpoint: 192.168.20.11, unit-id: 1 }
signals:
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 100], unit: "%", doc: "IO-01 sh.3" }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0, doc: "IO-01 sh.3" }
  - { signal: P101.Running, kind: DI, at: P101, table: holding, address: 2000, format: "bit:0", doc: "vfd p. 61" }
  - { signal: P101.RunCmd, kind: DO, at: P101, table: holding, address: 2100, format: "bit:0", doc: "vfd p. 62" }
  - { at: RIO.DI1, spare: true }
```

- `signal:` is `<equipment>.<name>`, and the equipment is a `plant.yaml` id.
  The tag is `<equipment>_<name>` (`P101_Running`) unless `tag:` gives the
  name on the drawing (`LIT101_Level`). Programs use the tag. Never declare
  the same tag again in `tags:`.
- A row on a channel (`RIO.AI0`) takes its kind and address from the
  module's group. A row on a networked device (`at: P101`) gives `kind:`
  and the register columns itself.
- An analog row gives `range:` with a raw range (on the row or the group),
  or `scale:`/`offset:`, never both.
- Take every row from the drawing or the device's document and say where in
  `doc:`. A row you could not find there is `unverified: true`. Never invent
  an address or a channel.
- `fail:` is what the signal does when its I/O is lost. nautilus does not
  enforce it on these drivers, and `naut check` says so (IO020). Silence it
  only with `allow: { IO020: "<where it is enforced>" }` once you know.
- An input only people read (a screen, a historian) gets `monitor: true`; a
  channel nothing uses is a `spare`.
- A signal a `devices:` row or a wiring instance already binds is listed
  with `at:` naming its point or member (`at: P101.Reference1`). The row adds
  no tag and no binding, and gives no `raw:`/`scale:`/`offset:`. Programs
  read the member (`P101.Current`) and write the point's command tag
  (`P101_Reference1`); give `kind:` only when it differs from the member.
- On a Logix project (`target.logix`), a card in the controller's rack is a
  module with no `driver:`: `{ id: DI1, part: 1756-IB16, slot: 1, kind: DI,
  channels: 16, alias: "Local:1:I.Data.{ch}" }`. Its rows are `at: DI1.2`
  (channels from 0), and each tag becomes an alias of the channel. Give an
  analog `range:` only; the card's own configuration scales it. A bench
  manifest with `bind: false` and no `target.logix` declares the same tags
  as plain tags.
- A row cannot bind a member of a struct tag in `tags:`: write the signal as
  its own tag.
- `naut io render` prints the tags and bindings the list derives; `naut
  check` holds it to the IO rules. `naut checkout init` writes the I/O
  checkout sheet from the list's rows.
- A customer's I/O list in a spreadsheet becomes rows with `naut io import
  <file.csv>` (columns are the row keys; `-dry-run` first). It merges into
  `io.yaml` and keeps its comments; read the summary's "rebinds" and
  "rescales" lines. `naut io export -o io-list.csv` writes the table back
  out. Check afterwards with `naut check`.
