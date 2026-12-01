---
title: Struct wiring
description: Give a plain IEC TYPE its I/O member by member, and declare its tags as instances, so one struct holds a device's readings, its commands and the program's own values.
---

:::note[Not in a release yet]
Struct wiring is on `main` and ships in v0.24. The v0.23 releases (v0.23.0, v0.23.1) do not have it, and neither do the VS Code extension and CLI you install today. Build `naut` from `main` to try it.
:::

**Struct wiring** gives a plain IEC `TYPE` its I/O member by member. The
type stays plain ST, written like any other. Beside it, a **wiring** says
where each member's value comes from, and an **instance** is a tag of the
type with the values that wiring needs (an endpoint, a unit id). A program,
an operator screen and a function block then see one struct per device: its
readings, its commands and the program's own values together.

This build runs struct wiring on **Modbus** and the **OPC UA client**
([OPC UA sources](#opc-ua-sources)). The rest of the design arrives
slice by slice (issue #1458), and what is not here yet is refused at load,
naming when it arrives (see [Not yet](#not-yet)). Nothing is run half-way.

## A pump

```iecst
TYPE PumpCmd : STRUCT
  Start    : BOOL;
  SpeedRef : REAL;
END_STRUCT; END_TYPE

TYPE Pump : STRUCT
  Running  : BOOL;
  Speed    : REAL;          (* % *)
  SpeedSP  : REAL := 50.0;
  Cmd      : PumpCmd;
END_STRUCT; END_TYPE
```

```yaml
# nautilus.yaml
wirings:
  - type: Pump
    params: { endpoint: null, unit-id: 1 }   # null: every instance gives it
    sources:
      drive: { driver: modbus, endpoint: "{endpoint}", unit-id: "{unit-id}" }
    members:
      Running:      { from: drive, table: coil, address: 0 }
      Speed:        { from: drive, table: holding, address: 4, format: int16, scale: 0.1, unit: "%" }
      Cmd.Start:    { to: drive, table: coil, address: 10 }
      Cmd.SpeedRef: { to: drive, table: holding, address: 20, format: int16, scale: 0.1, readback: Speed }

instances:
  - { name: P101, type: Pump, desc: "Lift pump 1", params: { endpoint: 10.0.0.11 } }
  - { name: P102, type: Pump, desc: "Lift pump 2", params: { endpoint: 10.0.0.12 } }
```

```iecst
PROGRAM Main
  P101.Cmd.Start := Demand AND NOT P101.Running;
END_PROGRAM
```

`P101` and `P102` are tags of type `Pump`. A member's address keys are the
Modbus manifest's own (`table`, `address`, `format`, `scale`, `offset`,
`scan-class`, and `rewrite` on a command), and a source takes `endpoint`,
`unit-id`, `word-order`, `byte-order`, `timeout` and `max-block`. The
project's Modbus driver carries the bindings; one is added when the project
has none.

## Member kinds

| Kind | Value comes from | Who may write it |
|---|---|---|
| `from: <source>` | the device, each poll | nobody: a program's assignment is never committed, and an API, OPC UA or Sparkplug write is refused |
| `to: <source>` | the program or an operator; the driver sends it | the program, an operator, a client the server opens it to |
| `memory: retained` or `memory: initial` | its initial value, then whoever writes it | the program, an operator, a client the server opens it to |
| `both: <source>` | the device, each poll; a write goes to the device, and the member shows it while it is in flight ([below](#both-members)) | the program, an operator, a client the server opens it to |

A member the wiring does not name is memory, retained (`SpeedSP` above).
`naut check` lists those members, so a forgotten entry is seen.

## Memory members

A memory member is **retained** unless its entry says `memory: initial`.
`memory: initial` on a struct (`Cmd: { memory: initial }`) covers every
member inside it that has no entry of its own.

- **Retained** members keep their value across a restart, a takeover and a
  redeploy, in the retain store beside the setpoints. Only those members
  are saved, never the instance whole: a restart never brings back a
  command or an old reading. They need a `retain:` section, as setpoints
  do; without one `naut check` warns, naming them, and each starts from its
  initial value on every restart.
- **Initial** members start from their initial value on every restart. A
  hot takeover carries them, as it does any state; a cold one starts them
  over.

The initial value is, in order: the instance's `set:`, the member's
initial value in the `TYPE` (`SpeedSP : REAL := 50.0;`), then zero.
`set:` gives memory members only, nested like a tag's `init:` or by path:

```yaml
instances:
  - { name: P102, type: Pump, params: { endpoint: 10.0.0.12 }, set: { SpeedSP: 40.0, Limits.Hi: 90 } }
```

**A redeploy keeps the plant's value.** A retained member keeps what it
holds when a redeploy changes its `set:` or its `TYPE` initial value, as a
tuned setpoint keeps its value over a changed `init:`. The difference is
shown, never lost: a retained member with an initial value written in the
project (`set:` or the `TYPE`) is a [parameter](/guides/parameters/),
named by its path (`P102.SpeedSP`), so `naut params diff` shows it
`repo-ahead`, and the parameter tools bring either side over to the other.
A member with no written initial value (a run-hours counter) is not a
parameter: there is nothing to deploy.

On a load, a retained value is not taken back when its member is gone,
its type changed (no INT to REAL conversion), or it is no longer retained
memory. It starts at its initial value, is logged, and is named in the
scan stats' `retainDiscardedMembers` (`/api/state`).

A redundant pair keeps retained members as it keeps setpoints: the
leader's image carries them and the standby writes them to its own retain
file, so a takeover keeps them. During a rolling upgrade, a member written
while the peer still runs a build from before retained members does not
survive a takeover to that peer, and an older build that rewrites the
retain file drops them: nothing was retained before, so nothing older is
lost.

## Commands

A `to:` member is the Modbus driver's own output, with the driver's rules.
It is bound write-only (its read-back is the `from:` member, not the
command's own register), so the first value a program writes after a start
is sent once, as for a `devices:` row's command tag; after that only a
change is sent, and after the write gate reopens or a takeover the command
is sent again (a level). On top of that:

- **Written per leadership.** A command that nothing has written since the
  start (or the takeover) is not sent, whatever it holds. Its initial value
  is a seed for the program, never a command, unless a force on it is
  released (below). The program usually writes its commands on its first
  scan, so they go out as before.
- **A [force](/guides/forcing/) counts as a write.** The forced value goes
  out, and when the force is released the command's own value goes out
  (what it holds with no force: the last write, else an adopted read-back,
  else its initial value), as for a forced output tag, so the device never
  keeps a value the member no longer reads. Two exceptions: an `event:`
  command is never pressed by a release (forced FALSE after a press, it
  stays FALSE at the device, and a forced TRUE released goes back to
  FALSE), and a command whose read-back has never arrived since the start
  sends nothing on release, nor when the device answers.
- **`event: true`** marks a BOOL command that must never be sent twice (a
  reset, a pulse; a number is refused, since no value of it is always safe
  to send late): its first value after a start, a takeover or a gate that
  reopened is a baseline, and only a later change goes out. One assigned
  while its device is unreachable is not sent late when the device answers
  again: the driver drops it, logs it and counts it (Modbus:
  `droppedEvents` on the device row). Its release (FALSE) still goes out, so the device is never left asserted.
- **`readback: <member>`** names the `from:` member that shows what the
  device did. A command of the same type that nothing has written yet takes
  the read-back's value when it first arrives. That is no command; it only
  means "commanded, not reached" does not show after every restart. A
  read-back of another type is not adopted: guard the expression with
  `WRITTEN()` instead (see [Expression members](#expression-members)). `GET /api/meta`
  reports each member's kind and read-back
  ([HTTP API](/guides/http-api/#get-apimeta)), so a screen can show what
  was asked beside what the device did.

## A block that takes an instance

A function block takes an instance as a `VAR_IN_OUT`, and one block then
serves every pump:

```iecst
FUNCTION_BLOCK PumpCtl
  VAR_IN_OUT P : Pump; END_VAR
  VAR_INPUT Demand : BOOL; END_VAR
  P.Cmd.Start := Demand AND NOT P.Running;
  IF Demand THEN
    P.Cmd.SpeedRef := P.SpeedSP;
  END_IF;
END_FUNCTION_BLOCK

PROGRAM Main
  VAR Ctl1, Ctl2 : PumpCtl; END_VAR
  Ctl1(P := P101, Demand := Level > StartLevel);
  Ctl2(P := P102, Demand := Level > StartLevel + 10.0);
END_PROGRAM
```

The block assigns commands and memory and only reads `Running`. A call
commits what the block assigned on that call and nothing else, so a
conditional `P.Cmd.SpeedRef` is not sent as a zero while there is no demand.

A program cannot assign a `from:` member (or an `expr:` member), itself or
through a block. `naut check` and the editor refuse it where it happens, on
the line, naming the member and its kind:

```text
main.st:7:1: error: calling Reset with P101 would assign P101.Running, which is
read from the device (from:): Reset assigns P.Running (lib/reset.st:5). Remove the
assignment, or wire the member as memory: (or to: for a command) if the program is
meant to set it, or pass a local variable of that type, which a block may assign freely
```

The same block called with a plain local variable of the type is fine, so one
block serves both. A whole assignment (`P101 := Spare;`) is refused when the
type has a `from:` member: assign the writable members one at a time.
Ladder and function-block-diagram programs get the same check, on the rung or
block that writes.

## Expression members

An `expr:` member is one ST expression, computed every scan of the main
task:

```yaml
members:
  Healthy: { expr: "Running AND NOT Fault" }
  FlowM3h: { expr: "FlowFromDp(DiffPress, {k})" }   # a FUNCTION of the project, a param
```

- A bare name is a member of the same instance first, then a project tag.
  `naut check` warns when a member hides a tag of the same name.
- It may call the standard functions and the project's own `FUNCTION`s, as
  long as they only compute: no `VAR_EXTERNAL`, no `VAR_IN_OUT`, no
  function block, no loop, no system function. `naut check` and the editor
  name the function, its line and the rule.
- **When:** after the inputs are read and before the main task's program,
  in dependency order (an expression reading another reads this scan's
  value). The other tasks read what the last main scan computed. A standby
  does not compute: the new leader does on its first scan, and a takeover's
  image never carries an expression's value.
- **Until what it reads has arrived** it is not computed: a BOOL is FALSE,
  and its quality is `notConnected`. Then its quality is the worst of what it
  reads. In `naut test` without virtual devices the test is the device: an
  instance's device members count as arrived from the first scan, holding
  what `given:` sets (their zero until then).
- **A fault** (an index out of range, a division by zero, a REAL result
  that is not a number or infinite) keeps its last
  value with quality `bad`. The log says when the fault starts and when it
  clears, the scan diagnostics (`scan.exprs.faulting` in `/api/state`) list
  the members faulting now,
  and the programs keep running.
- **A force** on an expression, or on a part of one of a struct type, holds
  it: the expression is not computed, and everything that reads it sees
  the force, so an alarm can be tried. When the force goes, so does the
  value it left: until its inputs arrive the expression is FALSE again.
- **An online edit** that changes a `FUNCTION` an expression calls compiles
  the expressions with it, and is refused whole if one no longer compiles,
  naming the member.
- **`WRITTEN(<path>)`** is TRUE once the `to:` member at path has been
  written since the start or the takeover, by the program, an API, OPC UA
  or Sparkplug write, or a force: a force counts as a write; after release
  the member's own value has been sent, so WRITTEN stays TRUE. An adopted
  read-back is no write. It is for a read-back of another type, which is
  not adopted:

  ```yaml
  Cmd.Power: { to: drive, table: holding, address: 4, format: int16, readback: PowerOn }
  PowerOff:  { expr: "WRITTEN(Cmd.Power) AND Cmd.Power <> 0 AND NOT PowerOn" }
  ```

  The path names one `to:` leaf, of this instance or another
  (`WRITTEN(P102.Cmd.Start)`), with constant indices. It reads no value, so
  it waits for nothing and its quality is good. The expressions run before
  the program, so a write the program makes shows on the next scan.
  `WRITTEN` belongs to expressions only: a program or a `FUNCTION` has no
  `WRITTEN`, and a `FUNCTION`, block or tag of that name keeps working
  everywhere, except that an expression calling `WRITTEN` while one is in
  scope is refused until it is renamed.

- **`ACCEPTED(<path>)`** is FALSE while the `both:` member at path is
  refused: the device did not show its last write within its bound
  ([both: members](#both-members)). It is TRUE otherwise, so an alarm on
  `NOT ACCEPTED(...)` says a peer did not take a write:

  ```yaml
  SpeedSPRefused: { expr: "NOT ACCEPTED(SpeedSP)" }
  ```

  It follows `WRITTEN`'s rules: one `both:` leaf, constant indices, no value
  read, expressions only.

An expression never writes, and nothing writes it: an API, OPC UA or
Sparkplug write to it is refused, as for a `from:` member.

## OPC UA sources

An OPC UA source names an `opcua-client` driver. A member's address keys
are the OPC UA manifest's: `node` (the node id), `namespace` (the
namespace's URI), `type` (the node's built-in type, when the member's IEC
type does not say it: a `REAL` member reads `Float` unless `type: Double`)
`scan-class` and `by-index`.

```yaml
wirings:
  - type: Pump
    params: { endpoint: null }
    sources:
      drive: { driver: ua, endpoint: "{endpoint}" }
    members:
      Running:      { from: drive, node: "ns=2;s={name}/Running", namespace: "urn:acme:drives" }
      Speed:        { from: drive, node: "ns=2;s={name}/Speed", namespace: "urn:acme:drives", type: Double }
      Cmd.Start:    { to: drive, node: "ns=2;s={name}/Start", namespace: "urn:acme:drives", event: true }
      Cmd.SpeedRef: { to: drive, node: "ns=2;s={name}/SpeedRef", namespace: "urn:acme:drives", type: Double, readback: Speed }
```

- **A source with its own `endpoint`** is a session of the instance's own:
  an `opcua-client` driver named after the instance, so its companion is
  `<Instance>__Online`. The `drivers:` section the source names is a
  template for how it connects (`security`, `security-mode`, `pki-dir`,
  `username`, `read-mode`, `scan-rate`, `reassert-on-reconnect`) and is not
  built itself. A source that names only the type `opcua-client`, with no
  section, connects with security None, and `naut check` says so.
- **A source with no `endpoint`** shares the one session of the `drivers:`
  entry it names, with its own endpoint and manifest (or none): every
  instance on it adds its bindings to that driver, and the companion is
  the driver's own `<name>__Online`, so one server outage is one companion
  going false.
- **A command needs `namespace:`**. A `to:` member addressed by namespace
  index alone (`ns=2;...` with no URI) is refused: a server that renumbers
  its namespaces would take the command at another node. A `from:` member
  read that way gets a `naut check` warning. `by-index: true` on the
  member says the index is meant (a device whose documentation gives an
  index and no URI): the command is then allowed and `naut check` warns.
  The device profiles' `devices:` rows set it themselves.
- A `STRING` member may read a `ByteString` or `ByteArray` node: it holds
  the octets as lowercase hex text (`type: ByteString`).
- A command's node is never read (its read-back is a `from:` member), so
  its first written value goes out once the session is live. A level
  command is commanded again when a session is re-established (unless the
  section sets `reassert-on-reconnect: false`); an `event:` command is not,
  and one raised while the server could not be reached is dropped, never
  sent late ([OPC UA client](/guides/opcua-client/)).
- Two commands on one node are refused, within an instance and across the
  instances on a shared session.

## EtherNet/IP sources and fills

An EtherNet/IP source shares the controller connection of the `eip`
`drivers:` entry it names (by name, or `driver: eip` for the project's one
eip driver), so its companion is that driver's `<name>__Online`. The entry
keeps its `host:` and its imported manifest (`naut eip import`), which holds
the controller's UDTs. A source with its own `host:` is not run yet. A
member names its controller tag with `tag:` (and may give `scan-class:`):

```yaml
wirings:
  - type: Drive
    sources: { plc: { driver: line-plc } }
    members:
      Speed:   { from: plc, tag: Drive1.Speed }
      Start:   { to: plc, tag: Drive1.Start, event: true }
      SpeedSP: { both: plc, read: Drive1.SpeedFb, write: Drive1.SpeedSP }
```

A **fill** reads one tag of the controller whole into the members its UDT
has, one read per poll. The type either extends the imported UDT, so the
paths are the controller's (`M1.Speed`), or wraps it in a member
(`fill: { member: Plc, ... }`, `M1.Plc.Speed`):

```iecst
TYPE Motor : STRUCT EXTENDS Motor_UDT   (* the TYPE naut eip import wrote *)
  Hours   : REAL;
  Refused : BOOL;
END_STRUCT; END_TYPE
```

```yaml
wirings:
  - type: Motor
    params: { tag: null }
    sources: { plc: { driver: line-plc } }
    fill: { from: plc, tag: "{tag}" }
    members:
      SpeedSP: { both: plc }                       # a controller member the program may write
      Refused: { expr: "NOT ACCEPTED(SpeedSP)" }
instances:
  - { name: M1, type: Motor, params: { tag: Line1_M1 } }
```

Every member the fill brings is `from:` unless the wiring makes it `both:`;
the wiring names one only for that, with no address of its own (the fill's
tag and the member's path are its address). The extension's own members
(`Hours`) are memory unless wired, and the fill never touches them. A
re-import that changes the UDT changes the base type, and your extension is
untouched. One controller tag written by two bindings (an imported writable
tag and a wired member) is refused.

### A Sparkplug edge's template

A `sparkplug-host` source fills a type from one Template instance an edge
node (or one of its devices) publishes. The fill takes `node:`, `device:`
(for a device's instance) and `metric:`, and the source shares the broker
connection of the `drivers:` entry it names. `naut sparkplug import -wiring`
writes the types, the host's manifest and a wiring file for every instance
the edge published; `--writable` on a member makes it `both:`, and a member
the edge says it reads or computes itself is refused.

```yaml
wirings:
  - type: Pump
    params: { metric: null }
    sources: { edge: { driver: site } }
    fill: { from: edge, node: W6, metric: "{metric}" }
    members:
      SpeedSP: { both: edge }    # commanded to the edge as NCMD (DCMD for a device's instance)
instances:
  - { name: P1, type: Pump, params: { metric: Pump1 } }
```

A `both:` member goes to the edge as a partial template: the instance's
metric with only that member in it, at the member's own datatype. The
companion is the node's (or the device's) online tag. The host's driver
must be `primary:` (the default): a passive host sends no commands. An
array member is never written, so it stays `from:`. A host with a `both:`
member bounds each publish to half a second: a broker connection that
stalls is dropped and reconnected rather than delivering a write after
the hold has refused it.

## IT-hardware sources and fills

A switch over SNMP, a server's BMC over Redfish, a host's exporter over
Prometheus: the `snmp`, `redfish` and `prometheus` drivers already deliver one
struct tag per port, fan or server, of the shared hardware types
(`hw_types.st`). A source shares the `drivers:` entry it names and its imported
manifest, which keeps every address, OID and credential name, so a wiring never
holds one. A fill names one of the manifest's struct tags, and the instance
*is* that tag. Its type extends the hardware type the tag has:

```iecst
TYPE Port : STRUCT EXTENDS SwitchPort
END_STRUCT; END_TYPE
```

```yaml
drivers:
  - { name: net, type: snmp, manifest: snmp_manifest.yaml }
wirings:
  - type: Port
    params: { tag: null }
    sources: { sw: { driver: net } }
    fill: { from: sw, tag: "{tag}" }
instances:
  - { name: Uplink, type: Port, params: { tag: SW1_Port01 } }
```

`Uplink.OperUp`, `Uplink.InBps` and the rest are the tag's members. The
instance's companion is the `<id>__Online` of the manifest source that polls
the tag, and its quality is the worst of that and the tag's own: an agent that
stops answering reads bad even when its last poll was good. A fill takes
`tag:` only, wraps nothing (`member:` is refused: extend the type), and fills
each tag once. A `from:` member outside the fill and `both:` are refused.

### Commands on SNMP and Redfish

A command is a `to:` member of the type's extension that names one of the
manifest's `writes:` (`write:`). The manifest keeps the OID or the action
target; the member never adds a write the manifest does not declare, and a
manifest with no `writes:` (they are off until a person adds one) sends
nothing: the load error names the write to add. The write must act on the
tag the instance fills.

```iecst
TYPE NodeCmd : STRUCT
  Restart : BOOL;
  ForceOff : BOOL;
END_STRUCT; END_TYPE
TYPE Node : STRUCT EXTENDS Server
  Cmd : NodeCmd;
END_STRUCT; END_TYPE
```

```yaml
wirings:
  - type: Node
    sources: { b: { driver: bmc } }
    fill: { from: b, tag: NODE1 }
    members:
      Cmd.Restart:  { to: b, write: NODE1_PowerCmd, value: 4, event: true, readback: PowerOn }
      Cmd.ForceOff: { to: b, write: NODE1_PowerCmd, value: 3, event: true }
```

A manifest write is an **action** or a **setting** (`kind:` on the write).

- An **action** (a reset, a reboot) is an `event:` BOOL member: its press
  sends the write once, its release sends nothing, and the event rules hold
  (never on a takeover or a reopened gate, never on a force's release, a
  held force never re-fires). `value:` is what the press sends: the value
  the scalar command tag would be set to (a Redfish reset type, 1 on to 4
  restart; an SNMP command value, mapped by the write's `set:`). Without
  `value:` an SNMP press sends `set:`'s `true:` entry. Each member of a write
  has its own value. Two actions of one write pressed in the same scan send
  **nothing**: the driver logs one line naming both and counts it (the
  driver's health `conflicts`). A press already queued when the gate closes
  or the device stops answering is still sent when it comes back, if that is
  within the source's `stale-after`; after that it is dropped. In a
  redundant pair, a press this controller sent and that was released while
  it stood by can make its first press after it leads again do nothing:
  release and press again (it errs toward not sending).
- A **setting** (a level the device holds) is a plain `to:` member, sent on
  change and once however many scans assign it: a BOOL through `set:`'s
  `true:` and `false:`, an integer as itself.

**SNMP writes default to `kind: action`.** A level such as `ifAdminStatus`
needs `kind: setting` on its manifest write, or the member is refused for
lacking `event:`. A Redfish write is a `ComputerSystem.Reset`, always an
action.

A write a member names is the member's: its scalar command tag
(`NODE1_PowerCmd`) is no longer bound, so there is one write path per
action, and `naut check` warns of a tag still declared under the old name
and names the member to use. A write no member names stays its scalar tag.

`naut snmp|redfish|prometheus import -wiring` writes all of this for a
manifest: see [Import as wiring](/guides/it-hardware/#import-as-wiring).

## both: members

A `both:` member is read from the device each poll and written by the
program, an operator or a client. It is bound on EtherNet/IP and inside a
Sparkplug host's fill today; Modbus and the OPC UA client follow. `read:` and `write:` give it a read address
and a write address of their own when the read-back is the same quantity as
the setpoint (`SpeedSP` above, read from `SpeedFb`). When two different
quantities are commanded and read (a start command, a running state), use a
`to:` with `readback:` (a `Cmd` group) instead.

- **Nothing is sent before it is read.** A `both:` member is not written
  until the device's value has been read since the start or the takeover,
  and an outside write before then is refused.
- **In flight.** From a write, the member shows the written value until
  the device shows it (a REAL compared as the controller's 32-bit REAL), or
  until three polls of the class it is read in have passed (never under
  1 s; on a Sparkplug host, 3 s). Then the write is **refused**: the member shows the device's value
  again, `ACCEPTED(<path>)` is FALSE, and the log says so once.
- **No write storm.** A program that assigns the refused value every scan
  sends it once, not every scan. A Sparkplug host sends each write once or
  not at all: one for an edge that is offline, or one it could not publish,
  is dropped, never held for later, and the rules here decide what follows. What sends it again: another value, an
  operator's or a client's write of it (a retry), the connection coming
  back after an outage (once per return), or a takeover. A device that
  shows the value late is accepted then.
- Two writers of one `both:` member (the program and another client of the
  controller) take turns, as two writers of one Logix tag do: assign it
  only when the logic means to change it.

## Params and overrides

`{param}` substitutes into a source's keys and a member's address keys. A
value that is one `{param}` alone takes the param's own type
(`address: "{reg}"` with `reg: 40` is the register 40). `{name}` and
`{desc}` are built in. An instance changes one member's address or source
with `wire:`, never its kind:

```yaml
instances:
  - { name: P103, type: Pump, params: { endpoint: 10.0.0.13 }, wire: { Speed: { address: 6 } } }
```

## Wiring files

`wiring-files: [wiring/pumps.yaml]` lists YAML files that hold `wirings:`
and `instances:`, resolved inside the project like `tag-files:`. Wirings,
instances and tags share one namespace across every file.

## Companions and quality

An instance on its own connection gets `<Instance>__Online` (and
`<Instance>__Outages` on Modbus), as a `devices:` row does; one on a shared
OPC UA session uses that driver's own companion.

An instance may read several connections, of any of these drivers (a
Modbus pump and an OPC UA level transmitter in one `Tank`). Each connection
of its own then gets `<Instance>_<source>__Online` (and `__Outages` on
Modbus), a shared one keeps its driver's companion, and
`<Instance>__Online` is their AND: TRUE only while every connection
answers, and FALSE after a read that failed. The runtime computes it after
each read; an outside write and a substitute are refused (substitute a
connection's companion instead), a force holds it, and it raises no alarm
of its own (each connection's own does). Two
commands on two connections changed in one scan are two independent writes,
in no guaranteed order: a sequence that needs an order writes one, waits
for its read-back, then writes the next. Quality is per member: the
root shows the worst of its device members, and a screen bound to
`P101.Speed` greys only that member. A fill whose value cannot be taken
(its shape is not the type's) makes every member it covers read `bad` until
one is taken, since what they hold is no longer the device's; a member that
arrived under its own path meanwhile keeps its own quality.

Over Sparkplug an instance publishes at node level, and each member that is
not Good carries its quality as a `Quality` property instead of dying with
a device: see [Wired instances](/guides/sparkplug/#wired-instances-node-level-with-member-quality).

## No command is lost without a word

Every command an instance sends must reach a driver. A project whose
instance has a command or a reading no driver binds does not start; the
error names the member and its key (`P101.Cmd.Start`). A write the drivers
of a multi-driver set do not claim is logged once, naming its key.

## Alarms

A wiring's `alarms:` puts an alarm on a member of every instance, with the
fields a device profile's alarm takes; `name:` and `notes:` may use the
params, `{name}` and `{desc}` (the instance's desc, else its name). An
alarm watches a top-level BOOL member: a reading (`from:`), an `expr:` or a
`memory:` member, never a `to:` command. For one inside a struct, add a
top-level member that mirrors it (`Overload: { expr: "Faults.Overload" }`)
and alarm that.

```yaml
wirings:
  - type: Pump
    # ...
    alarms:
      - { member: Fault, name: "{desc} fault", priority: high, on-delay: 2s, class: drive }
instances:
  - { name: P101, type: Pump, desc: Inlet pump, params: { endpoint: 192.0.2.10 } }
  - { name: P102, type: Pump, params: { endpoint: 192.0.2.11 },
      alarms: { Fault: { priority: low } }, offline-alarm: { on-delay: 30s } }
```

Each alarm is a rule over the instance's member (`P101.Fault`), read after
the project's own `alarms:` rules, so a project rule on the member wins. A
hand-written `alarms: defs:` entry with the same id is a duplicate (as for a
`devices:` row): turn the wiring's off on the instance
(`alarms: { Fault: false }`) to replace it.
It is held off while the connection the member comes from does not answer:
a `from:` member by its connection's companion, an `expr:` by the one
connection it reads (through the expressions it reads; a `devices:` row
counts as one), by `<Instance>__Online` when it reads every connection of
its instance, and by `<Instance>_<srcA>_<srcB>__Online` (its sources
sorted) when it reads some of them: an alarmed expression over two of
three connections is held off only while one of those two is down, never
for the third. The runtime computes that companion as it does
`<Instance>__Online`, and it is declared only for an alarm that needs it; a
source named like two others joined (`a_b` beside `a` and `b`) collides
with it, and the load says so. An alarmed expression that reads the
connections of two instances or devices is refused: no one tag says both
answer. A plain project tag a driver fills is not a connection here: an
expression over one is not held off when that driver stops. A `memory:`
member's alarm is never held off.

What is held off is said: each connection raises a comms-loss alarm while
it does not answer, high priority, class `comms`, after 5 s, and also when
it has never answered since the start. It is `<Instance>__Offline` for an
instance's only connection, `<Instance>_<source>__Offline` for one of
several, and `<driver>__Offline` once for a shared OPC UA session, however
many instances read it.

An instance tunes its alarms with `alarms:` (a member's `name`, `notes`,
`priority`, `on-delay`, `class`, or `false` to turn it off) and its own
connections' comms-loss alarm with `offline-alarm:` (`false`,
`{priority, on-delay}`, or those by source name). A shared session's alarm
is tuned on the wiring's source (`ua: { driver: plant-ua, offline-alarm:
{ on-delay: 30s } }`), the same in every wiring that names it. The order is:
the wiring, then the instance's tuning, then the alarm tuning overlay
(`alarms: { tuning: <file> }`), whose delays win over both; a turned-off
alarm has no id, so an overlay row for it is a `naut check` warning. As for
`devices:` rows, nothing is raised without an `alarms:` section, and
`naut check` warns.

Beside them, while the runtime's input read fails, the system alarm
`nautilus.input-read` is raised. Only the driver that cannot read is held:
its values, and the alarms on them, keep their last reading and read
`stale`, and its `__Online` companions read FALSE, so its comms-loss alarm
fires. Every other driver's values keep arriving. An `expr:` member over a
held value is evaluated on it and reads `stale` too. The error is the scan
stats' `lastIOError` (`/api/state`) and the log's.

## Not yet

| Refused today | Arrives with |
|---|---|
| `both:` on Modbus and the OPC UA client | a follow-up of slice 12 |
| an EtherNet/IP source with its own `host:` | a follow-up of slice 12 |
| a Sparkplug host member outside the fill (a metric of its own) | a follow-up of slice 14 |
| a wiring edit through the [live I/O apply](/guides/live-io-configuration/) | a restart applies it |

On a `logix` target an instance whose members are all memory is written
as the controller tag of its type, with its `set:` as the tag's initial
values: the same tag a `tags:` row of that type and `init:` writes. A
Logix tag keeps its value across a power cycle, so `naut check` warns
about the members nautilus would start over on a restart (`memory:
initial`, or every memory member without a `retain:` section).

On a `siemens` target the same instance is an element of the tags data
block, with its `set:` as start values. It is retained when its memory
members are. A data block retains a PLC data type element whole, so an
instance that mixes retained and `memory: initial` members is refused
until the writer translates it (#1560): make them all one or the other.

On a `logix` or `siemens` target `naut check` refuses a wired instance:
the writer writes the `TYPE`, but does not carry wiring yet (#1478), so
nothing on the controller would fill it, and so do `naut logix` and
`naut siemens` when they write the project. Two instances on one device
(one endpoint and unit id, however the endpoint is spelled), or an instance
on a device a `devices:` row already polls, are refused too: one device,
two connections. So are two commands of one instance on one register.

The design is `docs/design/one-struct-model.md` in the repository.
