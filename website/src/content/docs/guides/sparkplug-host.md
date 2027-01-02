---
title: Consuming a Sparkplug fleet
description: A manifest project as a Sparkplug B host application — consume a whole group of edge nodes as INPUT tags, write back via NCMD/DCMD, and pass the TCK host-application profile.
---

A `driver: {type: sparkplug-host}` section makes a project the **other
side of the wire** from [the edge-node guide](/guides/sparkplug/): instead
of publishing one controller's tags, it subscribes to a whole Sparkplug B
group and presents every edge node's data as `role: input` tags. Operator
writes go back out as NCMD/DCMD. Shape: a manifest-tier `io.Driver`, plus
`naut sparkplug import` to generate what it needs — mirroring
`naut eip import` end to end.

```yaml
driver:
  type: sparkplug-host
  broker: "tcp://mqtt.plant:1883"    # ssl://host:8883 for TLS
  group-id: Plant
  host-id: plant-scada               # STATE topic spBv1.0/STATE/plant-scada
  manifest: sparkplug_manifest.yaml
  primary: true                      # publish STATE (default)
  state-form: both                   # 3.0 JSON + legacy STATE/<host-id>
  reorder-timeout: 5s                # unfilled seq gap this long -> NCMD Rebirth (unless rebirth-requests: false)
  stale-after: 2m                    # silence this long -> node marked stale
  on-unknown: log                    # metrics the manifest never bound: log | ignore | strict
  rebirth-requests: true             # send NCMD Rebirth requests (default)
  command-max-age: 10s               # a command not sent this long after the change never is (default; 1s to 1h)
  keepalive: 30s                     # MQTT keepalive (default; 1s to 65535s)
tag-files: [tags/sparkplug.yaml]
```

Password (if the broker needs one) is **never in the file**:
`NAUTILUS_MQTT_PASSWORD`, the same rule the edge-node `sparkplug:` section
keeps. `broker`, `host-id`, `group-id` (or `group-ids`), and `manifest`
are required — a project missing one fails `naut check`, not
`naut run`, so a bad config never reaches the field.

Tags of your own that the host does not bind can live beside it: list a
[`type: memory` driver](/guides/modbus/#the-memory-loopback-beside-other-drivers)
with it under `drivers:`.

## Generating the manifest: `naut sparkplug import`

Three files are generated and committed — never hand-edited:
`sparkplug_types.st` (Sparkplug Templates as ST `TYPE`s, composed
automatically as a library — no entry needed in `nautilus.yaml`),
`sparkplug_manifest.yaml` (node/device/metric bindings, validated against
every birth at runtime), and `tags/sparkplug.yaml` (the tag list, via the
same `internal/tagfile.Render` `naut eip import` uses).

Two ways to generate them, producing byte-identical output for metrics
they share:

```sh
# Live: listen to a broker, ask every node heard from to rebirth
# (births aren't retained), generate from what birthed.
naut sparkplug import --broker tcp://mqtt.plant:1883 --group Plant

# Offline: from a committed site list — no broker, so CI can build a
# ~60-site central project with none of them online, and review a diff
# before the field work happens.
naut sparkplug import --sites sites.yaml --out .
```

```yaml
# sites.yaml
group: Plant
types:
  - name: Motor
    fields: [{ name: Speed, type: Double }, { name: Run, type: Boolean }]
sites:
  - node: W6                          # the Sparkplug edge_node_id
    metrics:
      - { name: Well/Level, type: Double }
      - { name: Pump1,      type: Motor, writable: [Speed] }  # a Template instance
    devices:
      - device: plc1
        metrics:
          - { name: Pump/SpeedSP, type: Double, writable: true, init: 0.0 }
```

`naut sparkplug browse --broker ... --group ...` prints what's on the
wire without generating anything; `naut sparkplug tags
sparkplug_manifest.yaml` re-derives just the tag file from an
already-committed manifest, no broker needed. `examples/remote-fleet/scada`
is a complete host project built this way, subscribing to the fleet's
three edge sites (`examples/remote-fleet/sites/*`) — its README ("Proof:
offline and live agree") walks both generation paths side by side, and
`docs/design/examples-dogfood.md` has the walkthrough as actually run.

## Types

`types:` and `tags:` name Sparkplug datatypes. A metric lands in the tag
store as the IEC type of the same width, and `sparkplug_types.st` declares
it that way:

| Sparkplug datatype | ST type |
|---|---|
| Boolean | `BOOL` |
| Int8, Int16, Int32, Int64 | `SINT`, `INT`, `DINT`, `LINT` |
| UInt8, UInt16, UInt32, UInt64 | `USINT`, `UINT`, `UDINT`, `ULINT` |
| DateTime | `LINT`, epoch milliseconds |
| Float, Double | `REAL`, `LREAL` |
| String, Text, UUID | `STRING` |
| Template | the generated `TYPE` |
| an array (Int32Array, BooleanArray, …) | `ARRAY [0..n-1] OF` its element |

Every integer is held as 64 bits and every real as a double, so the
width does not change what is held. The kind does, and so does an
integer's range:

- what a node sends must be the same kind as the manifest says: boolean,
  integer, real or string. A node may send a wider or narrower width (a
  nautilus edge sends every integer as `Int64` and every real as
  `Double`);
- an integer also fits a `Float` or `Double` binding while a double holds
  it exactly (up to 2^53 either way);
- an integer must be in the range of the declared type (or of a member's
  `iectype:`). It never wraps or clamps. The one exception is an unsigned
  64-bit tag (`UInt64` with no `iectype:`, `ULINT`, `LWORD`): a nautilus
  edge sends it as `Int64` with the same bits, so a negative `Int64` is
  read as the large unsigned value it stands for, from any node.

A value that does not fit is not applied: the tag, or the template
member, keeps what it had and is not `Good` until a value that fits
arrives. The log names the tag, the metric and both types, and says it
again no sooner than ten minutes later. A birth that does not carry a
bound metric makes its tag not `Good` in the same way, and the log says
`born=none`.

Data messages SHOULD NOT state a datatype (Sparkplug 3.0,
`tck-id-payloads-metric-datatype-not-req`), and an edge node may leave it
out of any metric or template member. The host reads such a value as the
datatype its birth stated, and holds it against the manifest as above. A
value it cannot read that way (no birth gave the metric a datatype, a float
arrives for a metric born an integer, or an Int64 arrives as an `int_value`
with its top bit set) is not applied, and the tag is not `Good`. A template born null states no types for its members, so they
stay unread until a birth carries them.

An array is written as its element plus a length, the
way `eip_manifest.yaml` writes one:

```yaml
types:
  - name: Get_TOD
    fields:
      - { name: EnableIn, type: Boolean }
      - { name: gettime,  type: Int64, arraylen: 7 }    # ARRAY [0..6] OF LINT
tags:
  - { name: W6_Levels, node: W6, metric: Levels, type: Double, arraylen: 3 }
```

The length is the contract. An array metric or template member of any
other length does not fit its binding: it is logged once and refused,
and the tag keeps its last value. It is never truncated or resized. A
template definition does not say how long its array members are, so
`naut sparkplug import` reads the length from an instance in the same
births. If two instances disagree, the import fails. An array member
with no instance in the births, and an empty array, are reported and
left out.

Sparkplug has no array of Templates, and no array of Text or UUID. The
manifest refuses those, along with `type: Int32Array` (write
`type: Int32, arraylen: N`).

Array writes are not supported yet, so an array binding cannot be
`writable:`. The manifest refuses it, and the import binds an array a
`--writable` glob matches as read-only and says so. A writable struct
binding whose type has array members sends its commands without them.
Each array member left out is logged once and counted under
`writes refused` on `/api/drivers`.

## The `__Online`/`__Rebirth` companions

The driver never invents or zeroes a value on death: **Sparkplug's own
semantics are that the last value received *is* the value** until a new
one arrives — the same contract the runtime already has for a driver read
failure. So quality rides on separate, driver-synthesized companions,
declared in the manifest like anything else:

- `<site>__Online` — `BOOL`, true from NBIRTH to the matching NDEATH, or
  until the host loses its broker connection.
- `<site>_<device>__Online` — the same, per device.
- `<site>__Outages` and `<site>_<device>__Outages` — `DINT`, the number of
  times the matching `__Online` has gone false since nautilus started.
- `<site>__LastBirthMs` — epoch ms of the last NBIRTH.
- `<site>__Rebirth` — `BOOL` **output**; a rising edge sends NCMD Node
  Control/Rebirth to that site — the operator's forced-resync button.

**Tags read zero until first birth — guard on `__Online`.** A tag's data
stays *absent* from the driver's snapshot until the site has birthed at
least once. In the tag store it reads as its `init:`, or the zero of its
type, meanwhile, so a site that is dark when the host starts does not
fault the programs that read its tags (see [Inputs from a device that is
down](/guides/tag-model/#inputs-from-a-device-that-is-down)); its quality
is `NotConnected` until the birth. A zero is not a reading, so interlock
logic gates on `__Online`, which is present from t=0 (`false` until the
first birth): `WellAlarm := W6__Online AND W6_Well_Level > 90.0`, never
`WellAlarm := W6_Well_Level > 90.0` alone.

The manifest names each companion. `naut sparkplug import` writes the
names on every node and device; a hand-written manifest can leave them
out to get the defaults above, or set one to rename a companion:

```yaml
nodes:
    - edgenode: W6
      onlinetag: W6__Online
      outagestag: W6__Outages
      birthtag: W6__LastBirthMs
      rebirthtag: W6__Rebirth
      devices:
        - { device: PLC1, onlinetag: W6_PLC1__Online, outagestag: W6_PLC1__Outages }
```

A binding may not take a companion's name.

**`__Outages` counts the falls of `__Online`.** The first birth is not an
outage, and a site that has not birthed yet has had none. A site counts
one on each NDEATH that matches its birth; a late will from an old
session does not count. A device counts one on its DDEATH and on its
node's NDEATH. A device that is already offline does not count again.

**Losing the broker takes every site offline.** `__Online` means the host
can reach the site now, as it does for every other driver. When the host
loses its own broker connection, or fails to reconnect after leaving a
session on purpose (a leader that loses its lease on a partitioned link),
every site and device it tracks goes `__Online` false at once and counts
one outage, as if each had sent an NDEATH. Their data reads `Stale`
straight away, without waiting for `stale-after`. Failed reconnects after
that count nothing more.

On reconnect a leader host asks every site to rebirth (unless
`rebirth-on-start` is off; then the first data a site sends asks for it).
A host with `rebirth-requests: false` asks for nothing and waits for a
birth another host asks for.
A standby under `redundancy:` asks for nothing, so its sites stay offline
and `Stale` until a birth it did not ask for, such as one the leader
requested. Each site and device comes back online at its next birth. That
birth does not count again, because the site is already offline. Stopping
nautilus counts nothing, and neither does a host that has not connected
yet, nor a reconnect after a leadership change that succeeds.

**A rebirth counts as an outage for each device that was online.** A node
rebirth takes the node's devices offline until each one's DBIRTH, so
their `__Online` falls. That is true whether the host asked for the
rebirth after a sequence gap or an operator pulsed `__Rebirth`. The
node's own count does not change, because the node stays online.

The counters only go up, so a program that
compares them with last scan's values never misses an outage between
scans. A program uses them to hold its outputs after an outage until an
operator acknowledges it; see [Holding outputs until an operator
acknowledges](/guides/groov-epic/#holding-outputs-until-an-operator-acknowledges).

## What the site has: `__Reported` and `__ReportedGood`

A tag you write shows what your program or operator asked for. Beside each
one the driver delivers two read-only inputs that say what the site has:

| Tag | Type | What it holds |
|---|---|---|
| `<tag>__Reported` | the written tag's | the value the site last reported, in a birth or in data |
| `<tag>__ReportedGood` | `BOOL` | `TRUE` exactly while that value is `Good` |

A program can't read a tag's [quality](#per-tag-quality), so the `BOOL` is how
it sees this one. Both change together, between scans:

```iecst
(* the site has the value asked for *)
Confirmed := W6_SP__ReportedGood AND W6_SP = W6_SP__Reported;
(* the site answers, and has another value *)
Differs := W6_SP__ReportedGood AND W6_SP <> W6_SP__Reported;
```

`__ReportedGood` says the report is valid, not that it agrees with you: the
comparison does that, and is right in the same scan that assigns a new value.
Compare a real with a tolerance (`ABS(W6_SP - W6_SP__Reported) < 0.01`): a
`Float` metric, or a site that keeps 32-bit reals, sends 33.3 back as
33.299999.

`<tag>__ReportedGood` is `FALSE`:

- from the host's first scan until the site has reported the tag in this run.
  `__Reported` reads its `init:` or zero meanwhile, and its quality is
  `NotConnected`;
- when the site dies (`NDEATH`, or `DDEATH` for a tag on that device), goes
  quiet past `stale-after`, or the host loses the broker. `__Reported` keeps
  the last value, `Stale`, until the site births again;
- while the host waits for a new birth because a message from the site was lost
  or had a metric alias the birth never gave. `__Online` stays `TRUE`, and
  `__Reported` keeps the last value, `Stale`;
- after a birth that leaves the metric or the member out. `__Reported` keeps
  the last value, `NotConnected`;
- while the site sends a null, a value the tag cannot hold, or a bad `Quality`
  of its own.

**A tag bound to one member of a template** (`member: SpeedSP`) gets both
companions like any other, with one condition: the manifest must bind the
template metric itself to a struct tag too. The host reads the member from
there. `naut sparkplug import` always writes that binding. Without it
`__ReportedGood` stays `FALSE`, and `naut check` warns
(`sparkplug/member-unread`).

```yaml
tags:
  - { name: W1_Pump1, node: W1, metric: Pump1, type: Pump }
  - { name: W1_Pump1_SpeedSP, node: W1, metric: Pump1, member: SpeedSP, type: Pump, writable: true }
```

**If you write the import files yourself**, this is the contract:

- every `writable: true` binding in the Sparkplug manifest has both, plain or
  `member:`. The manifest does not name them and cannot rename them: the name
  is the written tag's, then `__Reported` or `__ReportedGood`. A binding may
  not take one of these names;
- declare them in the tag file as inputs. An `init:` is not needed. A struct
  tag's `__Reported` takes the same `type:` as the tag:

  ```yaml
  - { name: W6_SP, role: output, init: 0.0 }
  - { name: W6_SP__Reported, role: input }
  - { name: W6_SP__ReportedGood, role: input }
  ```

- one you do not declare is no tag, and no program changes. Projects made
  before these tags existed load as they did; `naut sparkplug tags` adds them;
- in a program, `__Reported` has the type of the metric or member in the
  [types table](#types) and `__ReportedGood` is `BOOL`.

On a standby under `redundancy:` the written tags are `Stale`, and the driver
still has the site's own value and quality for `__Reported`. A standby runs no
scan, so its programs see it after a takeover. With simulated drivers
(`naut run --sim-only`) the site reports each value as soon as it is written,
so `__ReportedGood` is `TRUE` from the second scan; with
`--sim-drivers=offline` it stays `FALSE`. A struct wiring's
members have no companions: a [`both:`](/guides/struct-wiring/) member shows
the site's value itself.

## Per-tag quality

Beyond `__Online`, the driver implements `io.QualityReporter`: `Quality()`
returns a `map[string]io.Quality` naming, per binding, how much
its value is worth believing right now — non-Good entries only, so a
fully-birthed fleet reports an empty map. A tag never named in it is Good.

- A binding whose metric has **never been delivered** — the site has
  never birthed, the birth does not carry that metric, or what it sends
  does not fit the [declared type](#types) — is `NotConnected`: nothing
  to show.
- A binding with a value on file whose site is not currently online — an
  `NDEATH`, the host's own broker connection lost, a site gone quiet past
  `StaleAfter`, or (for a device-scoped metric) a `DDEATH` on just that
  device — is `Stale`. The value is real,
  just old.
- A binding whose site is online but waiting for a birth is `Stale` too.
  That is after a sequence gap left unfilled for `reorder-timeout`, whose
  data is dropped until the next NBIRTH, or after the site sent a metric
  alias its birth never defined. The values may be frozen.
- A binding whose site is online and has delivered its metric is `Good`
  (omitted), unless the site itself says otherwise:
  - a metric, or a Template member, that arrives `is_null` keeps its last
    value and reads `Bad` until a real value arrives;
  - so does one that arrives as a kind or an integer value the binding
    cannot hold, and a metric the last birth did not carry;
  - a metric, or a Template member, that carries a `Quality` property
    (Int32, the convention Sparkplug hosts such as Ignition read, and
    nautilus's own edge writes for [wired
    instances](/guides/sparkplug/#wired-instances-node-level-with-member-quality))
    reads what it says. The level in the top two bits decides: a Good
    level is `Good`; Uncertain with the substitute code (`1073742080`) is
    `Substituted`; Bad with code 516 (`-2147483132`) is `Stale` and with
    code 522 (`-2147483126`) `NotConnected`; every other code, Uncertain or
    Bad, and a property that is no integer, is `Bad`. Never `Good`. Over
    an `is_null` only `Stale` and `NotConnected` stand (anything better is
    `Bad`: the value held is the last one).
  - The next message that carries the metric or member without the
    property puts it back to `Good`; one that leaves the member out keeps
    its word. The property on a Template instance's own metric means
    nothing (its members carry theirs).
  - A member's word rolls up into its struct tag, the worst one (a member
    never read, beside members that were, as `Bad`). A site that is not
    online reads `Stale` whatever its metrics last said.

A **written** tag, plain or [member](#writing-template-members), shows what
your program or operator asked for, so its quality says whether the site
agrees:

- `NotConnected` until the site has reported a value for it. A birth may
  carry only some of a template's members: one the site has not sent since its
  last birth is `NotConnected`, and so does a whole struct tag until every member has come;
- `Stale` while the value the site last reported is not the one the tag
  shows. That covers a command on its way, one that was lost or refused, a
  value the site clamped, a pulse the site has reset, and a host that
  restarted and still holds its own value, which stays `Stale` until the
  tag is written again or the site comes to the same value. An array inside
  a struct is compared too, and a host never sends arrays;
- what a read-only tag on the same metric would say otherwise (`Stale` when
  the site is offline, `Bad` for a null or a value the tag cannot hold);
- `Good` when the site reports the value the tag shows. Writing a value the
  site already has is `Good` at once. A `REAL` may come back rounded to 32
  bits.

So a tag that is written normally reads `Stale` for one round trip. Some
written tags read `Stale` for longer, with nothing wrong:

- One whose program assigns a moving value every scan is almost always a
  step ahead of the site.
- A site that reports with a deadband does not report a small move of a
  setpoint. The tag is `Stale` until the site's maximum report interval, a
  bigger move or a rebirth. The same goes for a site that rounds to fewer
  digits than a 32-bit real.
- An output with no `init:` that nothing has written yet is not handed to
  the driver, so there is no value of yours to compare.
- On a standby under `redundancy:` every written tag whose site has reported
  is `Stale` (or worse), even when the site has the same value, and also on
  a replica that has led before: a standby
  sends nothing, so it can't vouch for one. After a takeover the new leader
  compares again, and a value it writes is `Good` once the site reports it.

An instance expression that reads a written tag takes that tag's quality,
and so does an instance member wired to one when this controller is also a
Sparkplug edge: it goes north as not good until the site agrees. A member
output needs its Template metric bound to a struct tag too (the import does
that); without one the host has nothing to compare and it stays
`NotConnected`.

A program can't read a tag's quality; it uses
[`__ReportedGood`](#what-the-site-has-__reported-and-__reportedgood). Screens get it with every frame: a
mimic label and a symbol's `bind:` show it, and so does `ValueText` when you
pass it. The setpoint fields (`WriteNumber`, `WriteToggle`, `SetpointGroup`)
don't, so put a label on the same tag beside one. If you disable a control on
quality, don't use the quality of the tag it writes, or an unconfirmed
command locks the operator out of trying again.

A struct wiring's [`both:`](/guides/struct-wiring/) member has the quality of
what the site delivers, because the runtime puts the site's value back itself. A
written tag's `__Reported` has the quality a read-only tag on the same metric
would have, except that it is `NotConnected` whenever the site's last birth left
the metric or member out. The other companions (`__Online`, `__Outages`, `__LastBirthMs`,
`__Rebirth`, `__ReportedGood`) get no verdict: `__Online` already **is** the
quality signal for the tags around it.

## Writes: DCMD/NCMD

An output binding's writes leave as `spBv1.0/<group>/NCMD/<edge>` (node
metrics) or `spBv1.0/<group>/DCMD/<edge>/<device>` (device metrics), QoS
0, retain false, full metric names (never aliases).

### Writes to a site that is down

**A command to a dark site is delivered once, when it comes back within
`command-max-age` (10 s) of the write, or never.**

:::note[Not in a release yet]
Until this ships, a command held for a dark site had no age limit: it went
out at the site's next birth however long the break was.
:::

An operator who dials a setpoint on a site showing `__Online: false` has
still asked for something, and for a short break the ask outlives the
outage: the write is held per site (the latest value per tag, up to 256
tags) and delivered on that site's next birth. Write twice while the site is down and the second
value is what lands, because that is what the operator asked for last;
the first, superseded one never goes out. Writing the setpoint back to
its value from before the outage is a write like any other: for a plain
output, that value goes out at the birth (below).

- **A plain output:** the parked command always goes out at the birth,
  unless it has [expired](#commands-expire-command-max-age).
  The host compares the site's value with the tag's only for the tag's
  [quality](#per-tag-quality), not to decide whether to send.
- **A template member output:** unless it has expired, the command
  settles against the value the birth reports. If the site comes back already at the commanded
  value nothing goes on the wire; if it comes back at anything else, one
  command goes out, for the members the operator touched.

A device works the same way. A command for a dark device is held even
when its node is online, and goes out on that device's next `DBIRTH`. A
device is dark after its `DDEATH`, after its node's death, and after a
node rebirth until its own `DBIRTH`. A device the host has never seen
birth is not dark: its commands go out with the node's.

`Status` counts both halves: `WriteQueued` is how many commands have been
parked, `QueuedWrites` how many are waiting *right now* (per site in
`Status.Nodes[].QueuedWrites`, and as a "queued writes" metric on
`/api/drivers`), and `WriteDrops` is reserved for commands that will
never be sent at all — a node no topic addresses, or a site whose queue
is full.

### Commands expire: `command-max-age`

:::note[Not in a release yet]
`command-max-age` and the expiry it sets come after v0.25.0; an earlier
`naut check` refuses the key. Sending an operator's repeated write again
([Commanding it again](#commanding-it-again)) also comes after v0.25.0.
:::

**The host sends a command within `command-max-age` of the moment your
program's value changed, or never.** A setpoint or a Run that was right
when it was written can start a pump long after anyone wanted it, so a
command held longer is dropped, whatever held it: a dark site or device,
no broker session, a closed [write gate](#redundancy), a failed publish
put back to try again. Holding a command never restarts its clock; a newer
value for the tag has its own.

```yaml
driver:
  type: sparkplug-host
  command-max-age: 30s   # default 10s; 1s to 1h
```

- **The default is 10 s**, from 1 s to 1 h. `naut check` refuses anything
  else, `0` included: there is no "never expire". The setting is per
  driver, so raising it for setpoints raises it for Run commands too.
- **A STOP expires too.** The host sees only values and can't tell a stop
  from a start: Run `FALSE` written during a break longer than the limit
  is not sent, and the pump keeps running when the site comes back.
- **Time the machine spends suspended counts.** The age is the larger of
  what the wall clock and the host's own running clock say, so a paused VM
  does not wake with old commands, and a wall clock set forward only makes
  one expire early.
- **A program repeating the value sends nothing.** An expired value stays
  the program's last one, so a program that assigns it on every scan does
  not command it again. A different value goes out as usual, and so does an
  operator's write of the same value ([below](#commanding-it-again)).
- **An expiry shows at once**, not at the next birth: one warning in the
  log per site (the tags, their age and the limit), `Status.WriteExpired`
  (in total and per site in `Status.Nodes[].WriteExpired`), and an
  "expired writes" metric on `/api/drivers`. The command leaves
  "queued writes" when it expires.
- **`both:` commands** of a [struct wiring](/guides/struct-wiring/) keep
  their own, stricter limit of about a second.

**Seeing a command that did not arrive.** The written tag stays not `Good`
while the site reports another value, and the
[`__Reported` companions](#what-the-site-has-__reported-and-__reportedgood)
say what the site has. Alarm or hold on the two disagreeing for a few
seconds while the report is valid:

```iecst
NotDeliveredTimer(IN := Run__ReportedGood AND Run <> Run__Reported, PT := T#5s);
RunNotDelivered := NotDeliveredTimer.Q;
```

The delay covers a command that is on its way: the site reports the new
value a moment after the host sends it.

**A limit no clock on the host can close:** a command the host sends just
before it learns that the site has died can sit in the network and land
when the site comes back, later than `command-max-age`. Stopping that
needs synchronised clocks on the host and the site.

#### Commanding it again

**An operator who writes a tag again at the value it holds sends it
again.** Pressing STOP a second time, from a screen or with
`POST /api/tags`, puts a STOP on the wire, even if the first one expired
or the site has moved off it since. It is a new command with its own
`command-max-age`. Writes through OPC UA and a Sparkplug edge's NCMD count
the same way. A program's assignment never does.

- **The program still has the last word.** A press of the value the
  program assigns goes out. A press of another value is replaced by the
  program's at its next scan, as any write to a tag the program assigns.
- **Repeated presses don't flood the site.** A held button or a client
  that repeats its write sends at most one command per tag per scan, and
  the host merges those within its 100 ms command interval.
- **A client that repeats its write keeps its command alive.** Each repeat
  is a new ask with a new `command-max-age`, so a STOP that a cyclic OPC UA
  writer or an upstream host re-sending its NCMD writes while the site is
  dark is delivered when the site comes back, however long the outage.
- **`__Rebirth` keeps its rule:** only a change from `FALSE` to `TRUE`
  asks for a rebirth, so writing `TRUE` again asks for nothing.
  [`both:` members](/guides/struct-wiring/) keep their own rule too.
- **Logix (EtherNet/IP) outputs** are written again the same way, when
  they are elementary (not a structure or an array). Other drivers (Modbus, OPC UA
  client, Siemens and the rest) are unchanged.

Don't make a program command a value again by handing over the site's own
value (`Run := Run__Reported`) for a scan:

- for a tag that is not a template member, that value goes out on the wire
  as a command;
- for any tag, the report lags a command the host has just sent: a STOP
  released at the birth is on its way while `__Reported` still shows the
  running value, so handing that over sends the old value after the STOP.

### After a site restarts

**After an edge node or device restarts, the host adopts the value it
reports; the program's held command is not re-sent until it changes.**

If a program holds a setpoint at 11 and the site reboots and births with
50, the site stays at 50. The program assigning 11 again changes nothing,
because its value didn't change; the next different value goes out as
usual. A command written *while* the site
was down is the case above: it is delivered when the site comes back
within `command-max-age`, and never after. To put a
value back after a restart, an operator can write it again
([Commanding it again](#commanding-it-again)), or drive it from the
site's own birth values in your program.

The same goes for a command lost when the host loses its broker.
Commands go out at QoS 0, as Sparkplug specifies, so the host can't tell
whether one sent just as the broker closed its session ever arrived. If
it didn't, the site's birth after the reconnect reports the old value,
the host adopts it, and the program's command isn't sent again until it
changes. The written tag reads [`Stale`](#per-tag-quality) for as long as the
site holds another value; a command the host couldn't send at all (no session) is still
delivered once it reconnects, if that is within
[`command-max-age`](#commands-expire-command-max-age).

## Writing template members

Most of the controls on a water-utility HMI live *inside* a UDT —
`Motor1.START`, `AnalogInput.HSP`, `LevelControl.LSP`. A Template
metric binds to one struct tag, and writing that struct back as a whole
would clobber every member the site's own logic is driving. So a UDT is
**never writable as a whole** — a `--writable` glob that matches a
Template metric is a hard error — and its controls are bound **per
member** instead:

```yaml
tags:
  - { name: W6_Pump1,       node: W6, metric: Pump1, type: Motor }
  - { name: W6_Pump1_Speed, node: W6, metric: Pump1, type: Motor,
      member: Speed, writable: true }
```

`member:` is a dotted path into the binding's `types:` shape — `Speed`,
or `Drive.Torque` to reach a nested template. The generated tag is a
plain **scalar** carrying the leaf member's type
(`W6_Pump1_Speed : LREAL`), so ST and the HMI bind it like any other
setpoint. Member bindings are **output-only** (`writable: true` is
required): reads keep coming from the metric's own struct tag, which
already carries every member's live value, so a fleet does not pay for a
duplicate input tag per member.

A write publishes a **partial template** — the parent metric's name,
carrying only that member — which Sparkplug B permits in NCMD/DCMD and
which nautilus's own edge merges member by member into its tag store.
Two members of the same UDT written in one coalesce window go out as one
partial template, not two metrics sharing a name. Members the host never
wrote are simply absent from the payload, so the site keeps them.

Generate them with a `--writable` pattern containing a `.`, matched
against `<metric>.<member.path>`:

```bash
naut sparkplug import --broker tcp://mqtt:1883 --group Plant \
  --writable 'PLC1/Pump/SpeedSP,Motor1.START,*.HSP,*.LVL.CTL*SP'
```

Each match generates its own tag, named `<prefix>_<metric>_<member path>`
— `Motor1.START` at site `W6` becomes `W6_Motor1_START : BOOL`. Offline,
a `--sites` file says the same thing with a list instead of `true`:
`{name: Motor1, type: Motor, writable: [START, LVL.HSP]}`.

### Outputs are commands: the baseline rule

**An output that has not moved since the host started is not a command,
and nothing goes on the wire for it.**

This matters more than it sounds. The runtime rebuilds and hands the
driver *every* output on *every* scan, and an output tag's value before
anyone writes it is its `init:` — the zero of its type by default. Take
that at face value and a host connecting to a fleet that is already
online publishes every writable output once, each carrying a zero nobody
asked for. For a member binding that zero is a partial template, and the
edge merges partial templates member by member, so every commissioned
setpoint in the writable set lands on `0` while the members outside it
sit there looking fine. A zeroed span reads as a configuration fault at
the panel; the site is then wrong for the rest of the run.

So the driver reads its output set as follows.

- **The first snapshot after `Start` is the baseline.** It is recorded
  and published to nobody: it describes the world at t=0, it does not
  command it. This differs on purpose from the Modbus and OPC UA
  drivers, which compare each output's first computed value with what
  their device holds and write it if it differs: those outputs drive
  the controller's own field device. A host's outputs are commands into
  *another* controller's state, and an edge node owns its setpoints, so
  starting a host never writes over them. The consequence: a host's
  first computed value is sent only when it changes afterwards. A value
  your program computes once, and never changes, is not sent to a site
  that holds something else.
- **Thereafter only a value that actually moved is a command**, and it
  is published once, however many scans hand it back afterwards.
- **A member output adopts the site's live value** the moment its parent
  template arrives — NBIRTH, DBIRTH, NDATA or a later rebirth. Dial a
  member to the value the panel already reports and nothing is sent;
  dial it anywhere else and one partial template goes out. Until the
  parent template has arrived a member's baseline is just its `init:`,
  and an operator write before the first birth still publishes.
- **A reconnect replays nothing.** Change detection tracks the runtime's
  output tags, not the broker session, so it survives a dropped
  connection intact. Commands genuinely raised while the broker was away
  are still queued. Losing the broker took every site offline, so they go
  out as each site births again after the reconnect, like any command to
  a dark site, if that is within
  [`command-max-age`](#commands-expire-command-max-age) of the write.
- **`__Rebirth` follows the same rule.** Only a rising edge is a command,
  and a `__Rebirth` that is already TRUE on the first scan is baseline,
  not an edge: a value held TRUE (or retained) across a restart does not
  ask every site to rebirth each time the controller starts.

None of this depends on how often the runtime calls the driver. The scan
loop hands the driver *every* output on the calls it makes, but it only
makes them when an output actually moved (plus the first scan, a scan
after a failed write, and the first scan after a redundancy takeover).
The rules above are written over the values, not the cadence — and a
command for a site that is down is held rather than retried, so it does
not need a call that will never come.

Host and sites can therefore be started in any order, and a site can be
commanded while it is down, if it comes back within
[`command-max-age`](#commands-expire-command-max-age).

### A host that commands edges drops a stalled link

A host with a `both:` member (a struct member the program writes and the
site can also change) bounds every publish at about **0.5 s**. If the
broker connection stalls for longer than that, the host **tears the link
down and reconnects** rather than keep writing into it. The reason is the
command: the runtime holds a `both:` command for a fixed window and, when
the host has not delivered it by then, treats it as refused. A command that
sat in a stalled socket and reached the edge afterwards would arrive after
the runtime had given up on it. Dropping the link makes the outcome
certain: the command either went out inside the window or died with its
session, and the runtime retries it.

What this means in practice:

- **A short network hiccup costs a reconnect.** Edges that name this host
  as their primary host see its STATE go offline and, while it is down,
  go to store-and-forward until it is back. Nothing is lost, but the
  history arrives late.
- **A flapping link is visible.** `Status.LinkLosses` counts the
  connections that dropped without the host choosing it, and
  `Status.LastLinkLoss` holds the reason of the latest one. Each loss is
  also logged at `warn` (`host: broker link lost`, with the reason and the
  running count), and `/api/drivers` adds `N link losses` to the host's
  detail. A count that keeps climbing means the broker path needs fixing,
  not the host.
- **The bound has a residual.** It covers the time the host spends handing
  a command to the socket. A command that is already in the socket's send
  buffer (the kernel has taken the bytes) when the link stalls can still
  reach the edge after the runtime gave up on it. The host cannot recall
  those bytes, and the edge cannot tell they are late: no edge-side
  expiry is applied, because the clocks of the controllers an edge runs on
  are often wrong. If a late command would be harmful, make the command
  idempotent (write the target value, not a toggle) and read the value
  back from the site's data to see what took.

## `/api/drivers`

`Kind: "sparkplug-host"`, `Name: <host-id>`. State climbs `error` (broker
down) → `connecting` (connected, no births yet) → `degraded` (any node
offline, or unknown metrics under `on-unknown: strict`) → `connected`.
`Devices` carries **one row per edge node** — `{ID: "W6", Online: true,
Detail: "12 tags · born 3m"}` — device sub-rows flattened as `W6/plc1`.
That's the same shape `DriverStatusPanel`/`DriverStatusCard` already
render for an `eip` driver, so a host project's per-site comms status
needs zero HMI changes. `Metrics` carries "queued writes" while commands
wait for a dark site, and "expired writes", the count of
[commands that expired](#commands-expire-command-max-age), once there is one.

## Passive hosts and rebirth requests

`primary: false` makes the host a passive consumer: it publishes no STATE
and sends no writes. It still asks for the births it missed, because
Sparkplug does not retain births: without asking, a passive host that
starts after a site's last birth sees nothing from it. Sparkplug 3.0 §5
lets any host application request a rebirth, primary or not. So a passive
host sends NCMD Node Control/Rebirth just as a primary one does: on
connect, on reconnect, on data before a birth, after an unfilled sequence
gap, and when an operator pulses `<site>__Rebirth`. Every other output
write stays unsent.

`rebirth-requests: false` turns every rebirth request off, including the
operator's `__Rebirth`, as the spec suggests making it configurable. The
host still goes online on births it did not ask for. With `primary: false`
as well, the host publishes nothing at all, so it can run on a read-only
broker account. Such a host sees a site only after that site's next
birth. A sequence gap it cannot fill, or an alias it does not know, leaves
the site online but its data `Stale` until a birth someone else asks for. The TCK's reorder-timeout check expects a rebirth request, so a
host that must pass it keeps the default.

## Redundancy

With a `redundancy:` section (lease-elected standby pair), only the
**leader** may claim to be online: `naut run` hands the elector to the
driver as its write gate, and the driver gates its STATE publish — and
every outbound NCMD/DCMD — on that leadership, not just on
`primary: true`. A standby that published STATE online anyway would flap
its LWT across every site in the fleet on every failover.

- **The standby** connects and consumes the group like the leader, but
  with no STATE will and no STATE birth, and its commands stay queued.
- **On promotion** the new leader reconnects with the will and publishes
  STATE online.
- **On demotion** the old leader stops commanding at once and publishes
  its STATE death before it reconnects as a standby. The death carries its
  own session timestamp, never a newer one, so an edge node that has
  already seen the new leader's birth ignores it. If it lands on the broker
  after that birth anyway, the new leader publishes its birth again, so an
  edge node that connects later still reads STATE online.
- **A leader that loses its lease and wins it back** does not send a
  command it held before as a new one, nor one that had
  [expired](#commands-expire-command-max-age): the value keeps its age.
  Nor does it send a value it has held since it started and never sent,
  such as a retained Run `TRUE` at a start: that is still no command.

Both controllers share the `host-id` (the STATE topic) but not an MQTT
client ID. Under `redundancy:` each controller appends its identity
(`POD_NAME`, or the hostname off-cluster) to `client-id`, so a pair never
takes over each other's broker session. A broker ACL keyed on the client
ID has to allow both.

A project without `redundancy:` has no gate. It is always the leader and
publishes STATE online from its first connect.

## Conformance

`sparkplug/host` passes the **Sparkplug TCK host-application profile** —
CI drives its own edge client (NBIRTH, DBIRTH, NDATA, a deliberate
sequence gap, DDEATH, NDEATH) into the TCK harness alongside the driver
and asserts a non-zero PASS count with zero FAIL, so an all-N/A run
cannot pass silently. Both TCK profiles — edge-node and host-application
— run on every push.

## From Go

The manifest section is the manifest form of the `host` package
(`sparkplug/host`, imported as `sphost`) — a custom topology (a host that
is also an edge, a bespoke discovery policy) uses it directly, as an
`io.Driver` in `runtime.Options`:

```go
import sphost "github.com/joyautomation/nautilus/sparkplug/host"

manifest, _ := sphost.ParseManifest(manifestYAML)
driver, err := sphost.New(manifest, sphost.Config{
    BrokerURL: "tcp://mqtt.plant:1883",
    HostID:    "plant-scada",
    GroupIDs:  []string{"Plant"},
    Primary:   true,
    StateForm: "both",
},
    sphost.WithDiscovery("log"),
)
driver.Start(ctx)

rt, err := runtime.New(runtime.Options{
    Program: program,
    Driver:  driver,
    Inputs:  driver.InputNames(),
    Outputs: driver.OutputNames(),
})
```

`New` never dials — it builds the whole driver (manifest, indexes,
companion tags) offline, so `buildDriver` can run inside `naut check`
and `naut build` with no broker in sight. `Start` owns the connection
and its own reconnect loop; `Stop` publishes the STATE death certificate
before disconnecting, which the TCK requires ahead of both clean and
unclean teardown.
