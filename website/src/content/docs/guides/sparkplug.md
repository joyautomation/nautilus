---
title: Publishing to MQTT (Sparkplug B)
description: Expose a controller's tags to any Sparkplug-aware SCADA host — faithful types, report-by-exception, and TCK-conformant birth/death — from one manifest section.
---

A `sparkplug:` section in `nautilus.yaml` republishes the controller's tag
store as a **Sparkplug B edge node**. Any Sparkplug-aware host (Ignition,
or anything else speaking spBv1.0) discovers the whole tag database from
the node's birth certificate — names, types, current values, and each
tag's `unit:` and `desc:` (as the `engUnit` and `documentation` metric
properties Ignition maps onto tag properties, on template members too)
arrive as data, not as configuration you re-enter on the SCADA side.

```yaml
sparkplug:
  broker: tcp://broker:1883          # ssl://host:8883 for TLS
  group-id: Plant
  edge-node: line1                   # default: the project name
  username: line1                    # password is NEVER here: NAUTILUS_MQTT_PASSWORD
  bdseq-file: /var/lib/nautilus/line1.bdseq
  writable: ["*_SP", "Pump*.Speed"]  # what a host may write; omit = read-only
  store-forward: 5000
  flatten-udts: false                # true: UDT members as plain metrics (below)
  default-class: { deadband: 0.5, max-interval: 30s }
  classes:
    fast:   { deadband: 0.1, min-interval: 1s, max-interval: 5s }
    alarms: { every-change: true }
  metric-classes:
    fast: ["PIT_*", "FlowGpm"]
    alarms: ["*_Alm"]
```

`naut run` (and a built binary) starts the node alongside the scan
loop; only `broker` and `group-id` are required. Types map faithfully
(below), and a host can write the tags `writable:` names back via
NCMD/DCMD (a setpoint written in the SCADA host lands in the tag store for
the program to act on). `Node Control/Rebirth` is honored.

## Types

| Tag type | Sparkplug datatype |
|---|---|
| `BOOL` | Boolean |
| any integer (`SINT` … `LINT`, `TIME`, an enumeration) | Int64 |
| `REAL`, `LREAL` | Double |
| `STRING` | String |
| a UDT | Template — its definition in the NBIRTH, each tag an instance |
| `ARRAY [..] OF BOOL` | BooleanArray |
| `ARRAY [..] OF` an integer | Int64Array |
| `ARRAY [..] OF REAL` / `LREAL` | DoubleArray |
| `ARRAY [..] OF STRING` | StringArray |

The runtime holds every integer as 64 bits and every real as a double, so
Int64 and Double are the honest datatypes, for an array's elements as for
a scalar: a Logix `gettime : ARRAY [0..6] OF DINT` publishes as an
Int64Array of seven.

A UDT that `EXTENDS` another (`Pump : STRUCT EXTENDS Motor`) publishes as one
Template: `Pump` with `Motor`'s members first, then its own. There is no `Motor`
definition and no base reference on the wire, since Sparkplug has no
inheritance. A nested UDT member stays a nested Template as above, and no path
changes: only the inheritance is flattened.

An array can be a tag of its own or a member of a UDT. In a template
definition its member's datatype is the array datatype, with no value,
like every definition member; each instance carries the elements. Arrays
travel in the metric's `bytes_value` as the Sparkplug 3.0 spec lays them
out: packed little-endian numbers, a BooleanArray as a 4-byte
little-endian count followed by its bits packed most-significant first,
and a StringArray as UTF-8 strings each ended by a NUL. Eclipse Tahu's
reference encoder agrees on all three. Report by exception treats an
array like a UDT: when any element moves past its deadband, the whole
array publishes.

Sparkplug has no datatype for an array of UDTs or a multi-dimensional
array. A tag of either kind is left out of the birth, and a UDT member of
either kind is left out of the definition and every instance. Each is
logged once, and the tag's other members and every other tag still
publish.

## UDTs on hosts that don't read Templates

A UDT tag publishes as a Sparkplug Template: its definition in the
NBIRTH, each tag an instance. Templates are standard Sparkplug B, but
some hosts skip Template metrics, and a UDT tag then never arrives at
all. `flatten-udts: true` publishes each member as a plain metric of its
own instead, named by its path with `/` between levels. Hosts show that
as a folder tree:

| `flatten-udts: false` (default) | `flatten-udts: true` |
|---|---|
| `P101`, a Template instance of `Motor` | `P101/Running` Boolean, `P101/Speed` Double |
| the `Motor` definition in the NBIRTH | no definitions |
| a nested UDT as a Template member | `P101/Drive/Torque`, at any depth |

The UDT member's `unit:` and `desc:` carry over to its metric. A `desc:`
on the UDT tag itself has nowhere to go and is left out. Report by
exception still decides per tag: the class and deadband that cover
`P101` cover all of its members. When `P101` publishes, a data message
carries only the members that moved since the last publish. A
`max-interval` heartbeat carries all of them. A host writes a member
back under the same name (`P101/Speed`), and it lands in the tag store
as `P101.Speed`. `writable:` patterns name that member path (`P101.Speed`,
`P101.*`), not the published name.

## Publish classes

Publish classes are report-by-exception groups, the Sparkplug analogue of
scan classes: `metric-classes` assigns tags to a named class by glob, and
everything unassigned uses `default-class`. Each class tunes when a change
is worth publishing:

- **`deadband`** — publish a numeric only when it moves more than this in
  absolute units. Zero publishes on any change.
- **`min-interval`** — never publish more often than this, even on change
  (debounce for noisy signals).
- **`max-interval`** — publish at least this often even when unchanged
  (heartbeat, so flat lines stay visibly alive).
- **`every-change: true`** — every transition publishes unconditionally,
  ignoring deadband and rate limits — for tags where each edge matters
  (alarms, counters). Unchanged samples still stay quiet.

## Devices and connection health

Every field connection is its own Sparkplug **device** under the edge
node, and its DBIRTH/DDEATH follow that connection's health: when one
meter's link drops, the host sees that device die — not stale values
pretending to be fresh — while every other device stays born.

| Driver | One device per | Device id |
|---|---|---|
| `modbus`, `snmp`, `redfish`, `prometheus` | source | the source's `id` |
| `eip`, `sparkplug-host`, `replay` | driver | the driver's `name:` (default: its type) |

A device carries the tags its connection delivers that the project
declares, in any role: a polled writable binding declared `role: output`
rides its device too. A companion such as `__Online` or `__Outages` is in
the device's DBIRTH only when the project declares it (in `tags:` or a
tag file); one that is not declared never reaches the tag store, so it is
left out rather than holding the birth back. A connection none of whose
tags the project declares makes no device. Everything else — computed tags, program state,
outputs, and every tag of the `memory` loopback, which is no connection —
publishes at node level. Two connections with one id would share a topic,
so that is a load error naming both; give a driver a `name:` to choose
its id.

### Wired instances: node level, with member quality

A [wired instance](/guides/struct-wiring/) (`P101`, a `Pump` filled by
`wirings:`) publishes at **node level**, whatever connection delivers it,
even an EtherNet/IP fill. Its memory members and commands stay reachable
when a connection drops, and adding a second source never moves the
metric. Its connection's `__Online` companion still rides that
connection's device.

So a dead connection is not a DDEATH for the instance. Instead each member
the runtime does not call Good carries a **`Quality`** property in its own
metric, birth and data alike, and a host that reads it (Ignition with
Cirrus Link's MQTT Engine) shows the member stale, not fresh:

| Member's quality | `Quality` (Int32) | Ignition shows |
|---|---|---|
| good | none | Good |
| stale (its connection is down) | `-2147483132` (`0x80000000` + 516) | Bad_Stale |
| not connected (never delivered) | `-2147483126` (`0x80000000` + 522), and the value `is_null` | Bad_NotConnected |
| bad | `-2147483136` (`0x80000000` + 512) | Bad |
| substituted | `1073742080` (`0x40000000` + 256) | Uncertain |

What we found on Ignition 8.3 with MQTT Engine 5.0.5, and what the edge
does about it:

- **The level is in the top bits.** A bare `516` reads as Good there.
- **The property is typed Int32.** Typed Int64, the host refuses the whole
  metric.
- **No property means Good.** A message that carries a member without it
  puts that member back to Good. So every message that carries an instance
  repeats the `Quality` of each member still not Good, a quality change
  publishes even when no value moved (past `min-interval` and the
  deadband), and recovery is the value without the property. A connection
  that drops is one NDATA, with each instance in it once.
- **It counts on members only.** The property is never on the instance's
  Template metric, nor on a nested Template's; each leaf member carries
  its own. Flattened (`flatten-udts: true`), each member metric carries it,
  and a member whose quality changed is sent even when its value did not.

**Hosts that ignore metric properties** see the node alive and the
instance's last values, with no change when a connection drops; only its
`__Online` companion dies with the device. nautilus's own Sparkplug host
is one until it reads `Quality` (slice 14 of struct wiring). Plain tags
keep the device birth and death above.

**A member the source refuses to serve** — a Logix AOI or UDT member with
External Access None, read through an `eip` driver — is the one exception
for plain tags: its Template member carries `Quality` Bad (from the
birth, or from the tick the refusal is found, even with no value moving),
because the zero the driver puts in its place is no reading.

**A link that blips.** By default a device dies on the first publish tick
its connection is unhealthy, and is born again on the first healthy one,
so one failed poll costs every host a DDEATH and a DBIRTH.
`device-death-delay` holds the DDEATH instead:

```yaml
sparkplug:
  broker: tcp://broker:1883
  group-id: Plant
  device-death-delay: 2s   # 0 (the default) to 1m
```

A device that recovers inside the delay sends nothing: no DDEATH, no
DBIRTH, one continuous life. One still unhealthy past it dies on the next
tick, so the DDEATH comes at most one publish interval after the delay.
Births are never delayed. **The trade:** nothing is sent for the device
while its death is held (no DDATA, not even a `max-interval` heartbeat),
so SCADA shows its last values with no quality and no updates, and a real
loss is announced the delay late. A change made meanwhile goes out once
the device recovers. 1–5 s suits a link known to blip; leave it at 0 where a host
must know at once. A rebirth (NBIRTH) decides every device afresh, so a
device unhealthy at that moment is left out of it, held or not.
The node's row on the dashboard (and in `/api/drivers`) shows the delay
as "DDEATH held", and any device whose death is being held right now
under "devices held".

### Template version, parameters and member properties

Every Template definition carries a `version`: a short hash (eight hex
digits) of what defines the type, which is its members' names, types, order
and kinds and its published param names. A change a host must notice changes
it, and nobody has to remember to bump it. A wiring may set `version:` to
keep the version an imported type published; two wirings of one type that
give different versions are a check error. A type has one definition, so
the version and the parameters below are one per type, whatever its wirings.

A wired type's params become the definition's Template parameters, typed by
their values (Boolean, Int64, Double, String). A default is given where every
wiring that declares the param agrees on it. Each instance carries the same
names with its own values, the way SCADA UDT parameters map onto them. A
param marked `publish: false` is left out, and so is one that feeds a source's
`endpoint` or `host`, unless it is marked `publish: true`: addresses do not
belong on a broker by default. `set:` and `wire:` values are never published.

Each definition member carries a small property set a host that does not
read properties ignores; the wire datatypes do not change:

| Property | Says |
|---|---|
| `kind` | where the value comes from: `from`, `to`, `both`, `memory` or `expr`. Left off a member that two wirings of the type wire differently, and off a nested struct member (its own type's members carry it). |
| `iecType` | the IEC type the datatype loses: `INT`, `DINT`, `REAL`, `TIME` or an enumeration's name. Left off where the datatype says it (LINT, LREAL, BOOL, STRING). |
| `enum` | an enumeration's members, `Idle=0,Run=10,Fault=11`. |
| `bounds` | an array's bounds, `2..4`. |

With `flatten-udts: true` there are no definitions, so no version, parameters
or properties.

## Writes

The node is **read-only by default**: an NCMD/DCMD that writes a tag is
refused unless `writable:` names it, and a command to an input is refused
whatever `writable:` says: its driver replaces it before every scan, as
the HTTP API and OPC UA also refuse it. A device carries only its
connection's inputs, so a DCMD writes nothing today. Anyone who can publish to the broker
can send a command, so this is what stands between the broker and a
controller. `Node Control/Rebirth` is always honored.

```yaml
sparkplug:
  writable:
    - LevelSP               # one tag
    - "Pump*.SpeedSP"       # one member of every Pump* UDT tag
    - Mixer                 # a UDT tag: every member
```

Patterns are globs over the tag name or a UDT member's dotted path,
matched in the tag's and member's declared casing whatever case a host
writes them in: `Pump*` does not open a tag declared `pumpHouseDoor`, even
to a command for `PumpHouseDoor`, and `LevelSP` opens `LevelSP` to a
command for `levelsp`. One that matches a tag opens all of its members. `*` matches any run of
characters and `?` any one. `[n]` in a pattern is an array index and `[*]`
any index, as in [`opcua.writable`](/guides/opcua-server/#writes); there are
no character classes.

:::caution[Changed after v0.19: no character classes]
Up to v0.19, `writable:` patterns were `path.Match` globs, where `[ ]` was
a set of characters: `Pump[12]` opened `Pump1` and `Pump2`. Now `[digits]`
is an array index, so `Pump[12]` names element 12 of `Pump`. A command
never writes an element, so the pattern opens nothing. Any other `[…]`,
such as `Fill[VW]alve`, is refused: `naut check` and `naut run` stop on it.
Spell the tags out (`[Pump1, Pump2]`) or use `*` / `?` (`Pump?`).
`naut check` warns about a pattern that matches no tag or member, and
says why when it has a `[`.
:::

A template command carrying
a writable member and a read-only one writes the first and refuses the
second. A command must also arrive where the tag is published: an NCMD
reaches only node-level tags, and a DCMD only its own device's (which,
being inputs, it is then refused). Array
writes are not supported yet: a command carrying an array metric, a
template command with an array member, or a metric named by index
(`Levels[1]`) has the array write refused. The
template's other members still apply. A command is written the way an
HTTP or OPC UA write is: a value the tag's type cannot hold (a String for
anything but a `STRING` or an enumeration, a number past an `INT`'s range)
is refused rather than changing the tag's type, and a forced tag refuses commands until the force is
removed. Every refusal is logged once per tag and counted as
`commandsRefused` in the node's status.

A command SHOULD NOT state a datatype (Sparkplug 3.0,
`tck-id-payloads-metric-datatype-not-req`). The node reads such a value as
the datatype it births that metric as, template members included. Integers
are born `Int64`, but many hosts pack a narrower one into `int_value`, so the
tag's declared type says how those 32 bits read:

| Declared type | `int_value` is read as |
|---|---|
| `SINT`, `INT`, `DINT`, an enumeration | a signed 32 bit number (`0xFFFFFFFB` is -5) |
| `USINT`, `UINT`, `UDINT`, `BYTE`, `WORD`, `DWORD` | an unsigned 32 bit number |
| a 64 bit type, `TIME`, or none | an unsigned 32 bit number; a negative one comes in `long_value` |

The type's range is then checked as for any write. An integer also fills a
`REAL` that holds it exactly (but not an `int_value` with its top bit set,
which may or may not be a sign). An enumeration still takes its member's
name. A float for an integer tag, and any other value the node cannot read,
is refused.

### Under `auth:`

With an [`auth:` block](/guides/auth/#sparkplug), a command write also needs
the block's `sparkplug:` grant: `write` on the tag's area. Without the grant,
every command write is refused (Rebirth still works), and `naut check` and
`naut run` say so:

```yaml
auth:
  sparkplug: operator   # or [{role: operator, areas: [receiving]}]
```

Every command write, written or refused, then goes to the audit journal as
`sparkplug:<host>` (the primary host, else the broker's host). That name is
a label: anyone who can publish to the broker can send a command, so the
broker's ACLs still decide who can.

## Primary host and store-and-forward

Set `primary-host` to a SCADA host's id and the node coordinates with that
host's STATE certificate: it defers its own birth until the host is
ONLINE (both the 2.x and 3.0 STATE encodings are accepted).
`primary-host-offline` says what it does when the host goes offline:

- `buffer`, the default: the node logs a warning and stays connected and
  born. It sends no NDEATH, and it stops publishing NDATA and DDATA until
  the host is back. With `store-forward` that data is buffered and
  replayed as historical once the host returns; without it, it is not
  sent.
- `disconnect`, the Sparkplug 3.0 behaviour: the node publishes NDEATH
  and disconnects, connects again with the next bdSeq, and births only
  once the host is ONLINE again. With `store-forward` it buffers while it
  waits and replays the data as historical after the new birth, as it
  does after a broker outage.

```yaml
sparkplug:
  primary-host: ScadaHost
  primary-host-offline: disconnect   # default: buffer
  store-forward: 5000
```

In `disconnect` mode the NDEATH is published before the MQTT DISCONNECT,
because a clean disconnect makes the broker discard the will; it carries
the ending session's bdSeq. An offline STATE whose timestamp is older than
the last online one is ignored, as the spec requires.

`store-forward: 5000` buffers up to that many data messages while the
broker is unreachable (or the primary host is offline) and replays them,
marked historical, once delivery resumes — so a gap in connectivity is not
a gap in the host's historian. The buffer is a bounded ring: when full,
the oldest record drops so recent data always survives, and the drain is
rate-limited so a backlog doesn't flood the broker on reconnect.

The buffer lives in memory, so by default a process that exits during an
outage (restarted to fix it, upgraded, crashed) loses it. Set
`store-forward-file` to keep it on disk:

```yaml
sparkplug:
  store-forward: 5000
  store-forward-file: /var/lib/nautilus/storeforward.log
```

Each record is appended to the file as it is buffered. On start, a
backlog the last process left there is loaded and replayed, marked
historical and with its original timestamps, after the node's first birth
(after the primary host is ONLINE, when there is one); once it has gone
out the file is cleared. A relative path is relative to the working
directory, like `bdseq-file`.

- **Durability.** Each record is one write to the file as it is buffered,
  so any process exit, `kill -9` included, keeps it. The file is synced to
  disk at most once a second while buffering (and on stop), which keeps a
  long outage from costing a disk flush per tick; a power loss can lose
  the last second of records.
- **At least once.** Records a replay sent just before the process exited
  can be sent again by the next one, as historical, with the same
  timestamps.
- **Bounded.** The file holds at most about twice the ring and loads as
  the newest `store-forward` records, as the ring would have kept.
- **Damage.** A torn last record (a crash mid-write) is skipped with a log
  line. A file that is not a store-forward file, or is damaged part-way,
  is renamed aside to `<file>.corrupt-<time>` and logged, and the node
  starts with what it could read. A file it cannot create or write at
  start (a missing directory, permissions) fails the start.

A replayed backlog carries the metric names it was buffered with: a tag
renamed between the two runs replays under its old name.

`bdseq-file` persists the birth-death sequence number across restarts, as
the spec expects; without it bdSeq restarts at 0 each run.

`naut run` does not wait for the broker at start: the programs scan and the
tag API answers whether or not it is there. A broker that is away, or that
takes the connection and says nothing, is tried every 5 seconds until it
accepts (an attempt it never answers is given up after 30), and the node is
born then, which is when the log says `sparkplug up`. The first failure is
logged once. Store-and-forward starts buffering at the first birth, so it
holds nothing from before it.

`keepalive` is how soon the broker notices a node that has gone silent: a
frozen process, a box that lost power, a cut link. It publishes the node's
will, the NDEATH, after one and a half keepalives with nothing heard, about
45 s at the default of 30 s, and a host marks the node dead then.

```yaml
sparkplug:
  keepalive: 10s   # default 30s; 1s to 65535s, counted in whole seconds
```

A shorter one costs a few more bytes on the link, and on a slow or lossy
link it can drop sessions that would have recovered. It does not cover a
program that hangs while its process lives: the MQTT connection still
answers. The host's [`keepalive`](/guides/sparkplug-host/) is the same key
for the other direction.

A dropped broker connection is a new session. The broker publishes the
node's will, an NDEATH with the old bdSeq; the node connects again with
the next bdSeq (retrying every 5 seconds until the broker accepts), writes
it to `bdseq-file`, and births with it. Its new will carries the same
bdSeq as its new NBIRTH, so a host applies the next death and discards a
will from the old connection that arrives late, after the new birth.
Commands, the primary host's STATE and store-and-forward carry on across
the reconnect as above.

Each node needs its own MQTT client ID (`client-id`, by default
`<group>-<edge-node>`; a redundant pair's members add their own name): a
broker closes a connection when another one arrives with the same ID. So
when the same project runs on two boxes, each takes the session from the
other. The node cannot tell this from any other loss, but it can see
that its connections do not last. After a second one in a row that ended
within a minute, it waits before connecting again, about 1 s, then twice
as long each time up to about 30 s, until a connection lasts a minute.
After the third it warns once, naming the client ID. The same applies to
a link that keeps flapping; with store-and-forward, what changes during
a wait is buffered.

## From Go

The manifest section is the manifest form of the `sparkplug` package —
custom drivers and richer topologies use it directly. `Start` there waits for
the first connection and returns its error; add
`sparkplug.WithBackgroundConnect()` to have it retried instead, as `naut run`
does:

```go
node, _ := sparkplug.New(rt, sparkplug.Config{
    BrokerURL: "tcp://broker:1883", GroupID: "Plant", EdgeNode: "line1",
    BdSeqFile: "/var/lib/nautilus/line1.bdseq",
},
    sparkplug.WithDefaultRBE(sparkplug.RBE{Deadband: 0.5, MaxInterval: 30 * time.Second}),
    sparkplug.WithPublishClass("fast", sparkplug.RBE{Deadband: 0.1, MaxInterval: 5 * time.Second}),
    sparkplug.WithMetricClass("fast", "PIT_*"),
    sparkplug.WithStoreForward(5000),
    sparkplug.WithStoreForwardFile("/var/lib/nautilus/line1.sf"), // omit: memory only
    sparkplug.WithWritable("LevelSP", "Pump*.SpeedSP"), // omit: read-only
    // Any io.Driver's tags can be a device; DBIRTH/DDEATH track its health.
    sparkplug.WithDevice(sparkplug.Device{
        ID: "plc1", Tags: driver.InputNames(),
        Health: func() bool { return driver.Health().Connected },
    }),
)
node.Start(ctx)
```

## Conformance

The node passes the **Sparkplug TCK edge-node profile** — CI runs the
`joyautomation/sparkplug-tck-go` harness against a live node on every push.
MQTT and protobuf live only in this package (protobuf also in the PLCnext
driver's generated gRPC stubs, for the firmware's data-access service).
The runtime core's one
dependency outside the Go standard library is `gopkg.in/yaml.v3`, which it
uses to read the project manifest.

## The other side of the wire

Everything above makes a project an edge node — one controller, publishing
its own tags. A project can also be a Sparkplug B **host application**:
`driver: {type: sparkplug-host}` subscribes to a whole group and presents
every edge node in it as `role: input` tags in one central project, with
writes going back out as NCMD/DCMD. See
[Consuming a Sparkplug fleet](/guides/sparkplug-host/).
