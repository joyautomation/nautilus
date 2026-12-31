---
title: "Redundancy & retained state: reference"
description: Run two controllers and a witness that elect one scanning leader and keep retained state across a takeover, or run replicas on Kubernetes; and keep setpoints and online edits across restarts.
---

This is the reference. For the steps to set up, check, fail over and deploy,
start at [Redundancy](/guides/redundancy-start/).

Two manifest sections turn a single controller into something you can
restart and replicate:

```yaml
retain: {}       # setpoints + online edits survive restarts
redundancy: {}   # elect one scanning leader (add peers: for a pair, below)
```

The way to run `redundancy:` without a cluster is **a pair**: two controllers on two
boxes and a small third voter, `naut witness`, with no cluster to install.
One controller scans (the leader), the other stands by with the leader's
state, and a takeover keeps the retained values, such as setpoints. That mode, with its
commissioning, is [A redundant pair without Kubernetes](#a-redundant-pair-without-kubernetes).

`redundancy:` also has a Kubernetes mode: replicas of one Deployment elect
a leader through a Lease, and `retain:` keeps its state in a ConfigMap. Both
speak directly to the pod's service account, with no operator to install.
Outside a cluster both degrade gracefully, so the same manifest runs on a
bench laptop and as a three-replica Deployment.

## Retained state

A controller loses two kinds of state on restart: the values operators
have written (setpoints, tuning, mode selections) and any program edited
online but not yet pulled into git. `retain:` persists exactly those:

```yaml
retain:
  file: retain.json        # outside a cluster (default retain.json)
  configmap: line1-retain  # in a cluster (default <name>-retain)
```

- **What is saved:** every `role: setpoint` tag; every tag marked
  `retain: true` in the manifest or declared in a library's `VAR_GLOBAL
  RETAIN`; every program's `VAR RETAIN` variables; and the source of any
  program that differs from what shipped (an online edit). Nothing else:
  inputs re-read from the field and outputs re-derive from logic. Any other
  tag is not carried between replicas, and nothing re-seeds it at a
  takeover. A restart starts it from its seed, because the process is new;
  a failover leader keeps its own copy, which is its seed if it has never
  led and what it last held as leader if it has. A program `VAR` that is
  not `RETAIN` starts from its declared value at every takeover. The PID
  does not persist its integral: after a restart or a cold takeover, a loop
  in `AUTO` starts at its `CV_MAN` and integrates from there.
- **Keeping state the logic owns:** run hours, start counts and a lead/lag
  pointer are state, not setpoints, so mark them. A tag:

  ```yaml
  tags:
    - { name: P1_Stats, role: state, type: PumpStats, retain: true }
  ```

  or a program variable, `VAR RETAIN runHours : REAL; END_VAR`. An input
  or an output cannot be retained: one comes back from the field and the
  other from the logic on the first scan.
- **Any shape:** a setpoint can be a scalar, a struct (UDT), or an array —
  an array of scalars, an array of structs, or a multi-dimensional array.
  A setpoint table in an `ARRAY` survives a restart or a failover like a
  single setpoint does. A struct or array comes back member by member
  onto the current tag, so if the project has since grown an array, the
  new elements keep their `init:` seeds; if it has shrunk one, the array
  keeps its seeds and the mismatch shows in `lastRetainError`. A setpoint
  cannot hold a function-block instance: the tag model refuses an `ARRAY
  OF TON`, or a struct with a TON member, as a tag's type, whether the
  manifest or a program's `VAR_EXTERNAL` declares it.
- **A value that no longer fits:** a tag, a `VAR RETAIN` variable or a
  block's variable takes its saved value only if the value fits the
  declared type. After a deploy that changes a setpoint from `STRING` to
  `REAL`, the saved text is not restored: the setpoint starts from its
  `init:`, and everything that does fit is restored. Each one is a warning
  in the log with the saved value, and the load counts in `retainErrors`.
  A refused tag also raises `__Substitute_Fault` in a project with
  substitutable inputs, until the next load (a restart on a standalone
  controller, a takeover on a pair). The next save writes the value in use over the saved one, so
  rolling the project back does not bring it back. The store keeps no type
  for a tag, so a change between types that share a value goes unnoticed:
  a `REAL` saved as 12 is a valid `DINT`.
- **Not a number:** a `VAR RETAIN` `REAL` saved as NaN comes back NaN; a
  tag saved as NaN starts from its `init:`. Inside a struct or an
  array, only the member or element that was NaN starts from its initial
  value.
- **When:** every 2 seconds, only when something changed, and only by the
  leader. An orderly stop (Ctrl+C, or SIGTERM from systemd or Kubernetes)
  saves once more after the last scan, so what was written before the stop
  is kept. It waits up to 5 seconds for that save, and logs it when the
  save fails or does not finish in time. A hard kill can lose at most 2
  seconds of operator input. The file store writes the new file whole
  under another name, syncs it to disk, renames it over the old one and
  syncs the directory, so on a journaling file system (ext4, the overlay
  file systems controllers boot from) a power cut leaves the old file or
  the new one, never an empty or half-written one. FAT, on some SD cards,
  makes no such promise. A file that cannot be read is moved aside to
  `retain.json.corrupt-<time>`, the error is logged, and the tags start
  from their initial values.
- **Load order:** retained values are applied before the first scan and
  win over the manifest's `init:` seeds — what the operator set last
  outlives what the project file said first. A single controller applies
  them before its tag API, OPC UA server and HMI answer, so no client ever
  reads a seed in their place; a replica applies them when it takes over.
- A retained online edit still shows as *modified* in the dashboard and
  `naut pull`, so the git loop closes the same way it always did.
- **A deploy wins:** an online edit is reloaded only by the same build it
  was made on. A build whose program for that task differs replaces the
  edit (logged, and named in `retainDiscardedEdits`), so pull the edit into
  git before you deploy over it. The replaced source stays in the store
  under `discardedPrograms` (the last one per task, never applied) for
  recovery. A build that already contains the edit just clears it from the
  store.

What a load did not restore is listed in
[`/api/state`](/guides/http-api/#what-a-load-did-not-restore). Store failures
surface there under `scan` (`retainErrors`, `lastRetainError`) — a save that keeps failing is invisible exactly until
the restart that needed it, so it must be visible while it is fixable.

## Redundancy

```yaml
redundancy:
  lease: line1   # default: the project name
```

Run the same controller as a Deployment with `replicas: 2` (or 3). The
replicas elect a leader through a Lease; the leader scans, the standbys
do nothing at all — no field I/O, no logic, no output writes. Suppression
by absence is the safety story: a stale replica cannot write an output it
never computes.

- **Failover** is bounded by the lease: 4 s worst case, and a clean
  shutdown (SIGTERM) hands the lease over so a standby takes it on its
  next 1 s tick.
- **A Lease created ahead of time is taken over.** If the Lease already
  exists (made by hand or by another tool), each replica writes its own
  4 s duration on every renew and takeover. A standby judges a holder by
  the longer of the stored duration and its own, so a Lease stored short,
  or with no duration, never lets a standby take over from a live
  leader. A long stored duration still holds back a takeover from a
  holder that never renewed it under naut: a Lease left at 3600 s by a
  holder that is gone keeps every replica standby for up to an hour. Let
  naut create the Lease. If you pre-create it, leave its duration out,
  and keep it out of anything that re-applies it (a GitOps controller
  with self-heal on): each re-apply writes the stored duration back.
- **The lease needs live scans.** A leader renews only while its scans
  are completing, so a leader that is still running but whose scan is
  hung (logic that never returns, a driver call that blocks) hands over
  too. A scan counts as hung once one scan has been in progress for
  longer than twice its task's period, at least 1 s and at most 2 s,
  whatever the period: a fast task that overruns now and then is not
  hung. A task that is **starved** between scans counts too: its next
  slot comes due and it doesn't run (a higher-priority thread on its
  core, say). It is flagged once that slot is overdue by the same bound.
  A task that runs every 10 s is fine between its scans until its slot
  is due. A standby's scans gate out but still tick on schedule, so a
  healthy standby is never starved. A hung
  leader stops renewing and closes its own gate (its drivers stop
  writing) on its first tick more than 2 s after its last renew, without
  waiting on the Lease API, so a call to it that fails or hangs cannot
  keep the gate open. The gate also closes by itself once the last renew
  is older than the lease (2 s while scans are hung), however late the
  elector's own tick is. The standby takes the lease once it lapses, 4 s
  after that renew: about 5 to 8 s from the start of the hang, and the
  two never lead at once. A hung scan that finally returns after the
  lease is gone writes nothing. A replica whose own scans are hung does
  not take the lease either, so a broken replica never takes over; it
  contends again once its scans complete. Each change is logged once,
  naming the stuck task. At start-up a replica may take the lease before
  its first scan, but its scan loops must be running within 8 s (twice
  the lease) or it lets the lease go.
- **A scan over about 2 s pauses the outputs.** A single scan that takes
  longer than about 2 s can close the gate before it completes, even when
  no other replica takes the lease. While it is closed, the drivers send
  nothing of their own. When the scan completes, the replica renews the
  same lease and opens the gate again: the program carries on where it
  was (no takeover: frames, timers, SFC steps and retained state are
  kept), and the drivers get every output once. Forces are dropped when
  the gate closes, as on any step-down. The scan clock is not zeroed on a
  resume, unlike a takeover, so the first scan's `dt` spans the stall.
  Only a lease another replica held in between makes the next opening a
  takeover. What that scan would have sent is not sent. When it keeps
  happening, the alarm `nautilus.scan-stall` and a warning say so
  ([Scan time and the lease](#scan-time-and-the-lease)); this lease's time is
  fixed, so shorten the scan.
- **A lease holder whose gate is closed answers its own API.** The lease
  still names it, so its leader address is its own: rather than forward a
  request to itself, it answers reads from its own store and refuses
  writes with 503 until its gate opens or another replica takes the lease.
- **Outside a cluster** (no service account), a `redundancy:` manifest
  runs standalone: it is always the leader, with nothing to hand over
  to, except that a hung scan closes its gate: 4 s after the last check
  that found its scans live, about 5 to 8 s into the hang. Drivers then
  stop asserting outputs on their own (a Modbus `rewrite:` keep-alive,
  for one), so a device's communication watchdog sees the silence and
  acts. The gate opens again once scans complete, and the program
  carries on as above.
- **Without `redundancy:`** there is no lease, but `naut run` still gates
  the Modbus, EtherNet/IP and OPC UA client drivers on live scans, on
  the same timing. A healthy project sees no difference: the gate is
  open from the start and the runtime is not coordinated (no takeover,
  forces kept). The groov EPIC (OptoMMP) driver and a Sparkplug host take
  no gate here, because they read any gate as "one replica of a
  redundant set".
- **On takeover**, the new leader re-reads the retain store (the old
  leader may have accepted retunes or edits while this replica idled),
  discards program frames so warm-start logic runs against live field
  values (`FIRST_SCAN()` is TRUE on its first scan, on every takeover,
  so initialisation under it runs as at a start), and zeroes its scan clock so the first `dt` is one scan, not
  the hours it spent standing by. Process state is deliberately **not**
  replicated — configuration travels through the retain store, process
  state re-derives from the field.
- **A `READ`/`WRITE` channel write leaves only from the leadership that
  posted it.** Each channel sends its requests one at a time, so a write
  can wait seconds behind another. It is checked against the write gate
  and the leadership (the lease's term) at the moment it is sent, not
  when it was posted:
  - if its turn comes while the gate is closed, it is dropped;
  - if it was posted in an earlier term, it is dropped, even with the
    gate open again: another controller may have led in between;
  - if the gate closed and reopened in the same term (a stalled scan that
    resumed, with nobody else leading), a write still waiting is sent.

  A dropped write ends with `ERROR` and `STATUS` -6 (lost), as on a
  restart. Reads are not gated.
- **A controller that takes over from standby sends every output once**
  through the Modbus, OPC UA client, EtherNet/IP and OptoMMP drivers,
  with the program's value, changed or not: the runtime hands the
  drivers the whole output set on the first scan as leader (after a cold
  takeover, once [every task has scanned](/guides/blocks-and-tasks/#the-start-every-task-once-in-list-order)), and those
  drivers send each one even if it equals what this controller sent the
  last time it led, since the leader in between may have written
  something else. A controller that started as a
  standby has no start-up baseline, so its first takeover commands every
  output, as the new active controller of a hot-standby PLC pair does; a controller that
  leads from its first scan keeps the baseline. `naut run` starts the
  drivers only after the elector's first decision (at most 5 s; a Lease
  read that fails at start is retried, not taken as standby), so a
  controller that acquires the lease at once is a plain start. One whose
  lease is still held by a predecessor that has not yet expired (a pod
  replaced under a new name) is a standby until it takes over, and so
  commands every output when it does. A Modbus `rewrite:`
  keep-alive re-asserts nothing until that push has given it the
  program's value. A driver sees leadership only by looking at its write
  gate, so a loss and regain between two looks is not seen (see
  [Modbus](/guides/modbus/#redundancy),
  [EtherNet/IP](/guides/ethernet-ip/#redundancy) and
  [groov EPIC](/guides/groov-epic/#redundancy)). EtherNet/IP and OptoMMP
  have no start-up baseline at all, so a plain start commands every
  output too. The hw drivers (SNMP, Redfish, Prometheus) do not do this:
  their commands are often pulses (a ForceOff sent twice powers a server
  off twice), so the first value after their gate opens is a baseline.
- **A standby leaves a device's communication watchdog to the leader.**
  Where the manifest sets a watchdog that any client's request feeds (a
  groov EPIC's `watchdog:`), the standby does not talk to that device at
  all, so a leader that keeps the lease but cannot reach the device lets
  the watchdog trip instead of the standby's polls feeding it. The
  standby loses its live view of just that device until it takes over
  (see [groov EPIC](/guides/groov-epic/#redundancy)), so its takeover
  waits for live inputs: the driver reports them not ready until its
  first read of the device, and the runtime holds the takeover (frame
  reset, logic and every driver's outputs) until then, at most 2 s
  (`runtime.Options.InputsWait`, 2 s), its scan loop still ticking.
  One hiccup in the dial can use up that wait: a first connect that
  fails waits about 1 s for its retry, and a lost SYN costs as much in
  the kernel. Past the wait the logic and every other driver's outputs
  run on stale inputs (the groov EPIC's own outputs stay held until it
  has read the unit).
  A watchdog the manifest does not name is still fed by a polling
  standby; the groov EPIC driver warns when it finds one. No other driver
  has a manifest-set watchdog of that kind; a Modbus `rewrite:`
  keep-alive is a write, and a standby sends none.
- **The HTTP API follows the leader.** Every replica serves the
  dashboard, and a standby reverse-proxies API traffic to the leader
  (the leader's address rides inside the Lease), so a Service in front
  of the replicas works. The replicas answer only `localhost`, an IP
  address or a name in `NAUTILUS_ALLOWED_HOSTS` unless a request carries
  the token, so the
  Service's names go in that list: a deployment from `naut new --deploy`
  sets `NAUTILUS_ALLOWED_HOSTS` to `name`, `name.<namespace>`,
  `name.<namespace>.svc` and `name.<namespace>.svc.cluster.local`
  (change the last for another cluster domain). The standby keeps the
  request's Host when it proxies, so the leader checks the same name.
  `GET /api/cluster` reports each replica's own view — mode, leader,
  transitions.
  On a redundant pair with `redundancy.public-urls`, it also lists
  `peers` (`name`, `url`, `leader`): the controllers as a browser opens
  them, never their peer-link addresses. The HMI kit remembers them, and
  when its own controller stops answering it goes to the one that does,
  the leader first (once per 30 s at most, so two dead boxes cannot make
  it bounce). Without `public-urls` the page stays where it is.
- **OPC UA clients of a pair.** With an `opcua:` section, each controller is its
  own OPC UA server: its ApplicationUri is the configured (or default) one with
  `-a` or `-b` appended. Each reports `RedundancySupport` (Cold), `ServerUriArray`
  (both URIs) and a live `ServiceLevel`: 250 for the leader, 200 for a leader
  with a standing warning, 100 for a
  standby that knows the leader and has a synced log, 1 for any other standby, and
  0 for a spare or a copy held by a duplicate mark. A client that holds a session
  to each keeps the higher. A write to a standby stays refused (`Bad_InvalidState`).
- **Browser sign-ins across a takeover.** A signed-in operator stays signed in when
  the other controller takes over, because the sign-in's record (a hash of the
  cookie, who it is, when it ends; never the cookie itself) goes through the
  operator log. Elevation is not carried: an elevated action asks for the password
  again. A sign-out, a changed password or a removed user reach the other controller
  through the log too, and a sign-out waits briefly for that, so a takeover right
  after cannot bring the session back. Signing in never waits for the log: with
  the log read-only or without a majority the session works on that controller only
  (the account chip says "local session", and the journal records it), and is
  replicated once the log returns. A copy of the log that is not known complete
  honours only local sessions.
  An operator signed in through an OIDC provider stays signed in across a
  takeover in the same way; each controller signs in at the provider with its
  own copy of `auth.oidc`, and the other controller pins the name to the same
  account ([OIDC on a pair](/guides/auth/#a-redundant-pair)).
  When a controller briefly refuses a request for that reason (the browser sees
  a transient refusal), the operator is asked to sign in again and gets a local
  session, so nobody is locked out.
  A session cookie belongs to one address. A browser that is sent from one
  controller's own address to the other's (what a built-in screen does when
  its controller stops answering) is on a different origin, so it does not
  send the cookie and the operator signs in again. Sessions survive a
  takeover without that sign-in only when operators use one address that
  moves with the leader: the floating IP, or a proxy or load balancer in
  front of the pair.
- **A floating address (optional).** Clients that follow `public-urls` or the OPC UA
  `ServiceLevel` do not need one; a client that knows one address does.
  It is also what keeps a browser on one origin, so an operator's sign-in
  survives a takeover without signing in again (see browser sign-ins above).

  ```yaml
  redundancy:
    floating-ip: {address: 10.0.0.50/24, interface: eth0}
  ```

  The leader adds the address after its write gate opens, and announces it with three
  gratuitous ARPs, looking at the gate again before each one. It announces again every
  few seconds while it leads, and puts the address back if something removed it. It
  drops the address within a few milliseconds of the gate closing (a drop in flight
  can add up to the kernel's own timeout), keeps removing it every second while the
  gate is shut, and drops it on an orderly stop before it hands the lease over. A
  spare or a copy held by a duplicate mark never has it, because its gate stays
  closed. After a kill, hang or pause the kernel keeps the address on the old box.
  Only the unit's `ExecStopPost` (below, required) or the restarted process, which
  clears it at start, removes it, so for that time two boxes may answer ARP for it
  and a client may learn the old box's address. That is client routing only: field
  writes are fenced by the gate, and the fenced box's API refuses writes. IPv4 and Linux only (elsewhere `naut run` says so and holds nothing), a host address of the interface's network (not the network or broadcast address,
  and not an address the box itself uses). After you change the address or its
  prefix length, or remove `floating-ip`, remove the old address from the box by
  hand. The browser's certificate must cover the floating address if you use
  HTTPS. `peers:` names each box's own address, never the floating one. The process needs `CAP_NET_ADMIN` and
  `CAP_NET_RAW`; with systemd, a drop-in adds them and removes the address when the
  process is gone (the `-` keeps an orderly stop, which has already dropped the
  address, from marking the unit failed; check the path of `ip` on your distribution):

  ```ini
  [Service]
  AmbientCapabilities=CAP_SYS_NICE CAP_NET_BIND_SERVICE CAP_NET_ADMIN CAP_NET_RAW
  CapabilityBoundingSet=CAP_SYS_NICE CAP_NET_BIND_SERVICE CAP_NET_ADMIN CAP_NET_RAW
  ExecStopPost=-+/usr/sbin/ip addr del 10.0.0.50/24 dev eth0
  ```

  keepalived is the alternative if the site already runs it. A PROFINET device under
  `redundancy:` stays refused until its takeover tests (F32-F34) pass.
- The identity shown in `/api/cluster` comes from `POD_NAME`, and the
  proxy target from `POD_IP` — both from the downward API:

```yaml
env:
  - name: POD_NAME
    valueFrom: {fieldRef: {fieldPath: metadata.name}}
  - name: POD_IP
    valueFrom: {fieldRef: {fieldPath: status.podIP}}
  # The Service's names, answered without the token (#819):
  - name: POD_NAMESPACE
    valueFrom: {fieldRef: {fieldPath: metadata.namespace}}
  - name: NAUTILUS_ALLOWED_HOSTS
    value: "water-scada,water-scada.$(POD_NAMESPACE),water-scada.$(POD_NAMESPACE).svc,water-scada.$(POD_NAMESPACE).svc.cluster.local"
```

### A redundant pair without Kubernetes

Two controllers and a small third voter, `naut witness`, can elect a
leader without a cluster. The leader streams its retained state to the
standby, so a takeover keeps it (below). Commissioning and
re-commissioning are below too.

```yaml
redundancy:
  peers:
    a: ctl-a:9450         # each controller's peer port
    b: ctl-b:9450
  witness: witness-host:9460
  state-dir: /var/lib/nautilus   # optional: default $STATE_DIRECTORY (systemd)
```

`state-dir` is where each controller keeps its voter state
(`quorum.state`) and the pair's operator-intent log. Leave it unset
under systemd and `naut deploy`, which set `STATE_DIRECTORY`
(`/var/lib/nautilus`). Set it, as an absolute path outside the project,
when you run `naut run` some other way: without either a member refuses
to start. The voter state must outlive every deploy, so never point it
into the project directory.

Each controller's peer listener binds exactly the address its own
`peers:` entry names, so the peer port is not open on the box's other
networks. Name an address of that box: an IP, or a name that resolves to
one of its network addresses. When the address is not usable yet (a
boot whose network or DNS is late, a cable out, or a name that resolves
to loopback here: a stock `/etc/hosts` maps the box's own name to
`127.0.1.1`) the controller starts anyway, says so in `GET /api/cluster`
and its log, and binds as soon as it can; until then the other two can't
reach its voter. A name that stays on loopback is a standing condition
until you fix it. A controller behind NAT, or in a container
with mapped ports, whose `peers:` entry is where the others reach it
rather than an address it has, sets `NAUTILUS_PEER_LISTEN` (for example
`:9450`) in its own environment to bind that instead.

:::caution[Hot and cold takeovers]
A takeover goes on **hot** from the old leader's state when the standby
was in sync with it, and is **cold** otherwise (below). A cold takeover
is a start: `FIRST_SCAN()` is TRUE on the new leader's first scan, so `IF
FIRST_SCAN()` start-up code runs again. A hot one is not: the state goes
on, and `FIRST_SCAN()` stays FALSE. The program can tell what happened
from [`TAKEOVER_SCAN()`, `HOT_TAKEOVER()`, `PEER_READY()` and
`TAKEOVERS()`](/reference/functions/#redundancy), and can hold its
outputs after a takeover until it is ready ([the takeover
hold](#the-takeover-hold), below). Live I/O applies are refused on a
pair. (`experimental: true`, the opt-in of earlier releases, is no longer
needed; a manifest that has it still loads.)
:::

**What a takeover keeps.** The leader streams its state to the standby
over the peer port: a full image at most every 100 ms, however long the
tasks' scan periods, sent only while it leads. The standby keeps each image's retained part in its own retain
file, written every 2 seconds when it changed, and once more, with an
fsync, at the start of its takeover. So the new leader starts with the
old leader's:

- retained tag values: setpoints, structured (UDT) and array setpoints
  included, with the parameter drift bookkeeping read against them;
- `VAR RETAIN` variables of every program;
- online edits not yet pulled into git (applied only on the same build,
  as after a restart);
- Web Push subscriptions (#722).

Alarm acknowledgements, shelves and substitutes travel through the
pair's operator-intent log instead, and are not taken from the stream.

Each image also carries every program's variables and the value of every
tag the field does not provide (state and memory tags, whoever wrote
them, retained or not, and a [global block
instance](/guides/tag-model/#a-global-block-instance) with the
frame of the program that calls it). Inputs are not carried (they come back from the
field) and neither are outputs (the first scan computes them).

**Hot or cold.** A takeover is **hot** when the standby holds an image of
every task and of the tags, of the same nautilus build, running the same
programs (an online edit included), no older than `hot-max-age` when the
standby wins the election, and its retain file took that image. The
voters must also vouch for it: no leadership came after the image, and
the old leader's last word was that this standby was in sync. The new
leader then goes on from it: timers keep running (the image's age, and
the wait for live inputs, count as elapsed), counters, SFC steps and
their step times, every program's variables and the carried tags go on
where the old leader left them. A READ or WRITE that was waiting for an
answer reports its request lost (`ERROR`). The old leader's last
outputs are not reused: the first scan computes them and sends the full
set.

Otherwise the takeover is **cold**: program state restarts from the
field as after a restart, and only the retained values above come
through. A tag an operator set that is not retained goes back to its
initial value. Anything that must survive a cold takeover, or a
restart, belongs in `retain`. A cold takeover where the standby did
hold an image is a warning on the new leader, with the reason, until a
standby follows it again; every takeover is in the audit journal
(`redundancy.takeover`, hot or cold, and why).

```yaml
redundancy:
  # ...
  hot-max-age: 4s   # default 3 × lease + 2 × the stream's interval; 0 = always cold
```

**What the voters vouch for.** Each voter records, in the write it makes
for every election it grants, the latest leadership it granted each
controller. The standby acknowledges each image it applies to the
leader, and the leader's lease renewals tell the voters how far the
standby is: the last image it acknowledged, and whether it was at most
one image behind. A standby that wins goes hot only when the voters that
elected it show no leadership after its image's, and say it was in sync.
Otherwise the takeover is cold, and the warning names why: a later
leadership, a voter that lost its state (a rebuilt witness) or runs an
older release, a standby that was behind, or no word from the old leader
at all. Both voters that elect the standby must know its position. A
restarted voter learns it again only once its restart wait is over and
it grants the leader's next renewal, about a lease and a quarter after
it starts; a takeover before that goes cold. After the controllers
re-adopt their witness (a rebuilt witness, or a re-adoption of the same
one), the witness can't vouch for a leadership that began before that:
until the next election, a takeover goes cold unless both controllers'
voters elect the standby (the warning says the pair re-adopted its
witness, or that the voters can't vouch for the image).

**How long a takeover took.** The new leader measures it from the newest
state it received from the old leader: when it was **elected** (its gate
first saw the lease), and when it was **leading**, running the logic
again, after the waits between: the flush of that state and the store's
read, the drivers' live inputs (a fresh read of every input before the
first scan), and the operator log's catch-up. The fault came after that
state, so both are upper bounds on the time from the fault; an outside
probe that watches for the new leader's election sees about the first.
They are in the journal's `redundancy.takeover` entry (`sinceLastStateMs`,
`electedAfterMs`, `waits`), in `GET /api/cluster` (`stream.takeoverSinceLastStateMs`,
`takeoverElectedAfterMs` and `takeoverWait{Prepare,Inputs,Log}Ms`, absent
when not measured) and in `naut redundancy status` ("elected 1.1s after
the old leader's last state, leading 1.6s after it (480ms waiting for live
inputs)"). They are not measured when no state from the old leader reached
this controller since it started (a standby that restarted, or never
followed), rather than measured from an older retain file.

**The takeover alarm.** Each takeover from the peer (a failover, a
switchover, a failback, a hand-back or a yield, never the pair's first
start) raises one low-priority system alarm on the new leader,
`nautilus.pair-takeover`, in the alarm list and the alarm journal. Its
text is that takeover's, on one line, for example "Redundancy: b took over
from a by failover, hot: elected 1.1s after the old leader's last state,
leading 1.6s after it (480ms waiting for live inputs)", with
"; 1 global block instance(s) reset: GC" when a hot takeover reset one
(see below). It returns to normal at once and stays in the list until
an operator acknowledges it. A project without an `alarms:` section has
no alarm engine, so no takeover alarm; the journal entry and status still
say it all.

On a new pair the controller you did not commission can lead first, and
gives way to the commissioned one as soon as that one can lead (a
yield: its operator log is unsynced). That is still the pair's first
start: when the leadership given up was itself a start and lasted at most
16 leases (at least 5 s), the yield is journalled but raises no alarm. A controller
that ran the plant alone for longer and then gave way was taken over
from, and that raises the alarm: "Redundancy: a took over from b by yield
(b's operator log was unsynced), ...".

The new leader calls a takeover a yield only when the old leader told it
so. If that word is lost, or either controller runs an older build, the
takeover is a `failover` and raises the alarm, at a new pair's first start
too. A controller that gives way during that brief start and dies before
the other has taken over still reads as a yield, with no alarm.

hot-max-age is judged at the election, on the oldest task state in the
image: the image's own age, and how much older that task's state was when
the image was taken. The new leader
starts at its first scan after that, so when every task has a long period
it starts up to the shortest one later. Each task's state is at most one of
its own scan periods older than the image, or, for a task in the middle of
a long scan, as old as the end of its last one. The journal entry and `GET /api/cluster`
(`stream.takeoverOldestFrameMs`) give the oldest task state a hot
takeover installed. A global block instance that gained its calling
program in an online edit while the image was being taken is not in that
one image; a hot takeover from it resets the instance to its declaration
(retained: to its retained value), and the journal entry and
`stream.takeoverInstancesReset` name it. The default covers a crash, a kill and a cut-off leader. Set it lower if
re-running up to that much of the logic after a takeover is worse for
your process than a cold start; 0 makes every takeover cold.

**What a takeover can lose.** The API answers a write without waiting for
the standby. A setpoint the leader accepted in the last
quarter of a second or so before it crashed may not have reached the
standby. (Longest measured over 120 kills on one machine, with scans of 0.4
to 0.9 s and a 1 s lease: 0.26 s.) A `stream-budget` that spaces the images further apart widens
that to its interval.

**A slow scan does not hold the images back.** While a task is in the
middle of a scan, the leader sends that task's state as its last scan left
it, and the tags as they are now. So the standby has what operators wrote
since, also to a tag that program writes, and nothing of the scan in
progress. After a hot takeover it is as if that scan had not begun: the new
leader runs it from the start, with the operator's value already in place.
Of the tags, a cold takeover keeps only the retained ones. So a write to a tag that is
not retained is lost in any cold takeover, even if the API accepted it long
before.

Three cases still wait for a scan to end, and a crash or a lost lease
before that can undo the setpoints accepted in it:

- **the first scan after a cold start or a cold takeover**, as there is no
  earlier state to send;
- **the first scan after an online edit**;
- **a sudden long scan in a task that is normally quick:** only for the
  tags that this program writes itself. (In a quick scan that wait is
  short: the scan soon ends.)

**With scans longer than the lease, do not count on any write:** the lead
moves before the scan ends, the takeovers soon go cold, and a setpoint the
controller accepted may go back to an older value. The alarm
`nautilus.pair-lead-moving` says so ([Scan time and the
lease](#scan-time-and-the-lease)). When the leader is cut off rather than killed, it keeps
scanning, and accepting writes, until its lease ends, so up to a lease
of writes is lost on an isolation. Counts go the same way: a hot
takeover after an isolation resumes from an image about one lease old,
so the counts taken in that window are lost (5 to 7 pulses of a 5 Hz
input with a 1 s lease on a test pair). A shorter lease narrows the
window. A standby that fell behind (a slow
link, a leader whose image is over the size limit) takes over with the
last image it kept: it logs how old that image is, and
`GET /api/cluster` shows it (`stream.takeoverImageAgeMs`).

**Both controllers need the same secrets.** Web Push subscriptions are
sealed under the pair's push key (`push.vapid-key` in
`alarm-secrets.json`): a standby with another key keeps them and sends
none. Keep the secrets file, and the users file when the project signs
people in, the same on both controllers.

**The stream's budget.** Images go out at most ten a second, and no
faster than `stream-budget` bytes a second allows (default 1 MB/s): a
bigger image stretches the interval, and is never dropped. `naut check`
warns when ten images a second would be over the budget, and when an
image would be over the 8 MiB limit (the leader then sends none).

```yaml
redundancy:
  # ...
  stream-budget: 1MB/s    # bytes a second: 500kB/s, 2MiB/s or a number
```

`naut redundancy status` and `GET /api/cluster` (`stream`) show how the
stream stands. On the standby: `in-sync`, `connecting`, `behind`,
`layout-differs` (it runs another program for a task, so it keeps no
frame for it; or its manifest carries another set of tags than the
leader's, which a block that a global instance holds laid out differently
also makes; or the leader runs an older nautilus that sends no tags, as
mid way through an upgrade; or its layout matches and its source does
not, as after changing only a program's body on one controller: that
standby acknowledges nothing, so `PEER_READY()` is FALSE and a
switchover is refused until both run the same program. An online edit
the stream carries is no difference while it keeps the layout and the
standby has a retain file. After rolling back an online edit on the
leader, restart a standby that ran the edit while it led: it keeps
running it, and failback waits until you do), `too-big`, `refused` (an image failed its term check, or
the retain file already stands after the leader's images), `not-persisted`
(the retain file cannot be written: a full or read-only disk) or `off`,
with the newest image's place (term, seq), its age on the standby's
clock, its lag from the leader's copy, and the image the retain file
holds. On the leader: `sending`, `no-standby`, `too-big`, or `held`.
Both show the controller's last takeover (`takeover`: `hot` or `cold`,
and `takeoverCold`, why).

**A leader that could not read its retain file streams nothing.** When
a takeover finds its retain file unreadable, the file is kept aside and
the controller runs on the manifest's initial values. Streaming those
would overwrite the standby's file, the last good copy, so the leader
holds the stream (`held`) for the rest of that leadership and both say
why. To run on the good values, stop that controller so the standby
takes over. To keep values set on that leader instead, stop the standby,
restart the leader (it takes over again from its own file, which its
saves made readable), then start the standby: it follows from there.
Setting values on the held leader alone is not enough, since the next
takeover is the standby's, from its own file. Anything but in sync (after a start's
first two leases) is also a warning, which holds a leader's OPC UA
ServiceLevel at 200.

A hot takeover does not need the file: when the standby's own retain
file cannot be read but it holds a good image, it takes over hot and
takes its retained values from the image. Those are then only in
memory until a save succeeds, and the leader warns of it
(`stream.retainInMemory` on `GET /api/cluster`) until one does: a power
cycle before that loses them. Check the disk the retain file is on. A
takeover over an unreadable file that cannot go hot takes nothing from
the image: it runs on initial values and holds its stream, as above.

**A controller whose own file is unreadable hands the lead back.**
Before a cold takeover runs on initial values because the controller's
own retain file cannot be read, it asks its peer once whether the
peer's file is good, and waits a quarter lease at most (250 ms at the
longest). A peer that is down refuses at once. The peer's file is good
when it reads, holds a place in the state stream at or after the newest
leadership the voters know of, the peer could lead now, and the peer has
not handed back itself. Then the controller hands the lead back: it
stops renewing and campaigning for 3 leases, and the peer takes over on
its own file. At a 500 ms lease the peer ran about 1 s after the first
election: about 2 leases, since a peer that has just lost its own lease
first backs off. The new leader warns that it runs on its own file,
with that file's place and age, until a standby follows it again. A
value changed on the other controller after that file's last image is
not in it. Without a good answer, the controller takes over on initial
values as above, and its journal entry says why there was no hand-back
(`noHandBack`). If the peer said yes but has not taken the lead within
the 3 leases, the controller campaigns again and runs on initial
values; it was elected again about 3.3 leases after its first election.
A controller hands back at most once a minute, or once in 20 leases if
that is longer. This is kept in its voter state, so a crash loop goes
from A to B to A and stops there. The wait is on the wall clock: a
hand-back time in the future (the clock went back) is ignored, and a
clock that jumps forward may end the wait early. A box with no
battery-backed clock that boots at a fixed date therefore forgets the
hand-back at each power cycle: give it a clock (NTP before naut starts).

**The lease and the takeover time.** The default lease is 1 s. From
the fault to the new leader, on loopback with peer TLS (100 runs a row):

| Lease | Leader killed, p50 / p99 | Leader isolated, p50 / p99 |
|---|---|---|
| 2 s | 2.01 / 2.77 s | 1.99 / 2.53 s |
| 1 s (default) | 1.02 / 1.27 s | 0.89 / 1.24 s |
| 500 ms | 0.57 / 0.70 s | 0.51 / 0.77 s |

On ARM controllers, an armv7 groov EPIC and a Verdin AM62 (PREEMPT_RT
Yocto image) each led a pair at 1 s for about 30 minutes, with the
standby and the witness on a PC, a 100 ms scan and the state on flash:
no lapse, renewals took 4.3 ms and 8.0 ms at p99, and at the worst
renewal about 720 ms of the lease was still left. The takeover's flush
adds a few milliseconds of flash write (11 ms at p99 for a 2 kB retain
file on that EPIC).

<a id="scan-time-and-the-lease"></a>

**Scan time and the lease.** A leader whose scan takes too long shuts its
own write gate, so that a hung controller cannot hold off its standby. The
limit for one scan is twice the task's period, but at least a quarter and at
most half of the lease:

| Task period | Limit at a 1 s lease | Limit at a 2 s lease |
|---|---|---|
| 100 ms | 250 ms | 500 ms |
| 200 ms | 400 ms | 500 ms |
| 1 s or more | 500 ms | 1 s |

A task that starts a scan later than its slot by more than the limit counts
too. Any task can shut the gate, not only the main one.

The gate opens again when the scan ends, but what the main scan would have
sent meanwhile is **not sent**. A program that is always this slow never
drives its outputs, though it runs and its tags look normal. So the
controller says so, from the second such scan within a minute (or within
three of the task's periods, if that is longer) until as long passes
without one:

- the system alarm `nautilus.scan-stall` (high, class `system`), in a
  project with an `alarms:` section. It names the task and the limit it
  passed, and pages through the escalation policy that matches it, but
  not when scans outlast the lease (below);
- the same line in the warnings of `/api/cluster` and `naut redundancy
  status`, with or without alarms.

**When scans run for about a lease or longer, do not count on the
project's own alarms to page.** The lead then moves between the controllers
on about every scan, and a page may only leave from the leadership that saw
the alarm. A pair pages one more alarm for this:
`nautilus.pair-lead-moving` (critical, class `system`), in a project with an
`alarms:` section, through the escalation policy that matches it.

- **A value written meanwhile may be undone**, even one the controller
  accepted; the alarm says so. Write it again once the lead stays, and check
  it.
- **Both controllers page it**, each once for every level: expect two pages.
- A controller raises it when slow scans have cost it the lease twice
  within a minute (or within three of the task's periods, if that is
  longer). A lease lost for another reason, such as a switchover, does not
  count. It needs no output: a pair that only reads and alarms has it too.
- **The first page takes a few seconds**, as the same controller must lose
  the lease twice: at a 1 s lease about 5 s from one and 7 s from the other
  with scans of 1 to 3 leases, 10 and 12 s with scans of 8.
- **It ends by itself** a minute (or those three periods) after the last
  lease lost to a slow scan. A later spell pages again, from the first
  level.
- **Nobody acknowledges it**, and it cannot be shelved. The HMI's alarm
  list shows it while the controller that answers (the leader, when there is
  one) has it. As the lead moves, the row can come and go for a few seconds
  at the start and at the end.
- **If only the standby has it**, neither HMI lists it: a standby shows the
  leader's list. It still pages, and that controller's own `/api/cluster`
  and `naut redundancy status` carry the same line in their warnings.
- The HMI's alarm journal has rows for it only when the project's journal has
  a sink (`file` or `postgres`).
- A pair on a Kubernetes lease has no such alarm.

**From which scan length nobody is paged for any other alarm depends on the
task's period.** Such a page needs a main scan that ends while the
controller still has the lease it started on. The leader renews its lease
until the scan passes its limit (the first table above), so the lease runs
out at the latest about that limit plus one lease after the scan began. A
50 ms task has a limit of a quarter of the lease, a 300 ms task at a 1 s
lease half of it, so its longer scans still end in time now and then. Whether
the scan computes or waits on a driver makes no difference.

Measured on a pair with a 1 s lease and a 50 ms task, 25 s at each length:

| Every main scan takes | The lead | `pair-lead-moving` pages | Pages for any other alarm |
|---|---|---|---|
| 0.7 of the lease | stays | none | one for each alarm |
| 0.9 of the lease | moves now and then (1 and 3 times in two runs) | none or one | sent, and sent again by the next leader |
| 1.0 to 1.1 of the lease | moves on about every scan | one from each controller | sent again and again (6 to 15 for one alarm) |
| 1.2 of the lease or more (to 8) | moves on about every scan | one from each controller | **none** |

A scan busy computing gave the same picture as one waiting on a driver
(0.7, 1.0 and 1.3 of the lease). With a 300 ms task, scans of 1.2 and 1.3 of
the lease still paged the project's own alarm (3 and 4 times in 20 s), and
scans of 1.4 to 1.8 paged it no more.

- A task whose scans follow each other by more than a minute and by more
  than three of its periods (a 70 s scan on a 1 s period) is not reported.
- If two tasks stall in turn, the text names the one that stalled last.
- On a Kubernetes lease, losing the lead just after a slow scan can count
  as one more slow scan.

One slow scan alone is only logged. To fix it, shorten the scan, or raise
`redundancy.lease` and give the witness the same `--lease`; a takeover then
takes longer (the table above). A single controller has neither the alarm
nor the need: it sends its outputs when the slow scan ends.

**What a lease tolerates.** The leader renews every quarter lease, a
lease runs 99 % of its length from the send of the renewal that won it,
and the write gate closes the fence margin (70 ms, below) before it
ends.

- **A stalled leader** (a hung host, a slow disk): its write gate closes,
  and its outputs stop, once the stall passes about 0.67 s at 1 s (up to
  0.92 s, by where it falls between two renewals), or 1.41 s at 2 s. The
  lease and a takeover follow shortly after.
- **A link outage** to both voters costs less: a lost renewal is tried
  again only at the next quarter lease, so an outage of just over half
  the lease (0.5 s at 1 s, 1 s at 2 s) can cost the lease. A vote round
  trip longer than an eighth of the lease always fails.
- **A slow disk** at the voters: a voter answers a vote only once it has
  written its grant to disk, and a vote waits an eighth of the lease for
  the answer. A slower write still counts: the controller asks the same
  vote again every eighth of a lease, and a voter that already granted it
  answers at once. The last ask goes three quarters of a lease after the
  first and waits until seven eighths. So each voter's write, with any
  write waiting ahead of it, must finish within seven eighths of a lease
  (875 ms at 1 s, less the network's round trip; measured: 870 ms
  elects, 880 ms does not), or no controller wins a vote, after a
  failover or a switchover alike.
  That fails safe (never two leaders; the outputs stay off), and the
  logs say so. Each controller and the witness time every state write,
  from the ask to on disk, and warn when one passes half that budget. At
  start each times three writes of a probe file in its state directory
  and logs an error when the disk is too slow for the lease (it starts
  all the same). A voter that wrote a grant only after the controller
  that asked had stopped waiting says so. A controller that has seen no
  leader for four leases logs an error that names why, voter by voter:
  it does not answer, it refused, its answer is not counted (and why),
  or it answers but has not confirmed its write. A slow disk is named
  only where it was measured. In a project with an `alarms:` section it
  also raises the system alarm `nautilus.pair-leaderless` (below).
- **A controller that can send but not hear** (a one-way link fault):
  it keeps asking for a vote it never hears answered, for three quarters
  of a lease, and each ask holds the voters to it for a lease. So the
  voters are free of it 1.75 leases after its first ask, and the
  controller that can reach both voters takes over within about 2.25
  leases of that first ask (2.25 s at 1 s; measured in the simulator),
  not one.

Choose 2 s for:

- devices that answer a write slower than about 0.7 s (a BMC, a slow
  gateway): the write budget is below;
- a WAN or VPN link to the witness: a vote waits an eighth of the lease
  for its answer, 125 ms at 1 s;
- a heavily loaded host.

`naut check` warns of a lease under 1 s, the shortest measured on ARM.

**The witness's lease.** `naut witness --lease` defaults to 1 s too, and
the witness refuses a vote with a longer lease. A pair with a lease of
its own gives its witness the same `--lease`, before the witness is
upgraded to this release (a witness that serves several pairs takes the
longest of their leases). If it doesn't, the pair runs on its two
controllers alone: if either stops, control stops. Each controller the
witness refuses says `no fault tolerance: the witness refuses this
controller's votes` with the fix (`naut redundancy status`,
`/api/cluster`, the dashboard), the leader's OPC UA ServiceLevel drops
to 200, and a project with `alarms:` raises the system alarm
`nautilus.witness-lease`. All of it clears once the witness takes the
lease. A witness lease longer than the pair's is safe but slows a
takeover toward it: a witness left at `--lease 2s` keeps a 1 s pair's
takeover near 2 s.

**Upgrading across the change of the default (2 s to 1 s).** A pair
without `lease:` moves to 1 s with this release. Upgrade the standby,
then the leader, the witness last: a 1 s witness would refuse the old
2 s pair. While the two controllers differ, the upgraded standby says
`this controller refuses controller <name>'s votes`, and the old leader
keeps leading on the witness's vote alone: don't restart the witness
until both controllers are upgraded, since losing it then costs a
takeover, and keep that window short. It clears once both run the new
release (the upgraded controller shows it, and its leader a ServiceLevel
of 200, until the old one's first vote after its restart). A pair that keeps
2 s sets `lease: 2s` and starts the witness with `--lease 2s`.

**Writes leave in time.** The leader stops writing a little before its
lease ends, not at the end: the fence margin, `net-delay` (the plant
network's delivery time) plus `send-margin` (scheduling slack), 70 ms at
the default 1 s lease (and at 2 s). Every write to a device checks leadership just
before it goes out and must be done within the lease left minus
`net-delay`; a write still unanswered then has its connection reset, so
nothing it queued arrives late. Modbus TCP, EtherNet/IP, Redfish, SNMP
and Prometheus commands, OPC UA client writes, OptoMMP outputs and
READ/WRITE channel writes work this way now; the PROFINET device checks
leadership before every frame it sends (its raw Ethernet frames have no
connection to reset); the rest follow. On a pair the OPC UA client's
connection is made so that every close of it is a reset, so a server sees
a reset, not a clean close, whenever the client reconnects. A Sparkplug
host publishes a command only under the leadership it was computed in,
but the broker forwards it to the edge on its own timing: the edge's comm
watchdog covers that last hop.
Leave both keys unset unless the plant network is slow: then set them,
and keep their sum under a quarter of the lease (a longer one is
refused).

**A slow device costs a write.** A write may take as little as three
quarters of the lease minus `net-delay` (0.7 s at the default 1 s
lease, 1.45 s at 2 s). A device that answers slower than that has the write abandoned
and its connection reset, even with the leader healthy. A Modbus or
EtherNet/IP write is sent again after the reconnect: a Modbus write sets
a value and EtherNet/IP writes a tag, so a second one does the same. An
SNMP or Redfish command is never queued again: the source reports its
**outcome unknown**, because the device may have carried it out (a slow
BMC's reset) after nautilus stopped waiting. A Redfish action is never
retried, and an SNMP set goes out once (`retries:` applies to polls
only), so an action-valued object (an outlet reboot) never runs twice
because an answer was lost.

Each write cut at its send deadline is counted by device. `naut
redundancy status` and `/api/cluster` (`writesCut`) show about the last five
minutes, for example `writes cut at the send deadline (last 5 min): plc1
14, bmc2 3`: a device on that line answers slower than the pair's send
budget, so lower its `timeout:` or lengthen `redundancy.lease`. A write
that was not started because the gate was closed is not counted.

A source's `timeout:` is kept as it is (it bounds its polls too): on a
pair, each write is cut at its own send deadline whatever the timeout
says. `naut check` warns when a timeout a source that takes writes sets
is longer than the budget, since that device's slower writes will be
cut: lower it if the device answers well within it, or lengthen the
lease. EtherNet/IP has no
timeout setting, so the same applies to a controller slower than the
budget. A command queued under one leadership is never sent after the
controller lost the lease and won it back: it is dropped and the source
says why.

```yaml
redundancy:
  # ...
  net-delay: 50ms         # default: 50 ms, less on a lease under 400 ms
  send-margin: 20ms       # default: 20 ms, less on a lease under 320 ms
```

**A Sparkplug edge node on a pair.** Only the controller that leads
holds the edge node's MQTT session. The standby does not connect at all,
so it publishes nothing and takes no commands. A switchover or a failover
is a plain death and birth, not a seamless handover:

- On a switchover the old leader sends its NDEATH and disconnects before
  the standby takes over (it waits at most a quarter lease for that, then
  goes on, silent). After a failover the broker sends the old leader's
  NDEATH itself, once it notices the connection is gone (up to one and a
  half keepalives, 45 s by default). A leader cut off from its peer and
  witness but not from the broker stops publishing when its lease runs
  out, and sends its own NDEATH.
- The new leader connects once its takeover is done and sends an NBIRTH
  with a bdSeq that differs from the old leader's last one. The standby
  learns that number from the leader's state images, so a host that
  matches deaths by bdSeq ignores the old leader's late NDEATH.
- A host that ignores bdSeq would mark the edge node offline on that late
  NDEATH. The leader watches its own NDEATH topic and sends its NBIRTH
  again when one arrives, so the node ends up online.
- Each controller connects with its own MQTT client id: the `client-id:`
  (default `<group-id>-<edge-node>`) followed by `-a` or `-b`. Allow both
  on the broker.
- The leader publishes the pair's state in a `Redundancy/` folder of node
  metrics: `Role`, `PeerState` (the state stream: `sending`, `no-standby`),
  `Takeover` (`hot`, `cold` or `none`), `Hold/Active` and `Hold/Until`
  (the takeover hold), `LastSwitchoverAt` and `LastSwitchoverReason`.
  The reason is `switchover` (an operator's), `failback`, `hand-back`
  (the other controller could not read its retained values and handed
  the lead back), `yield` (the other controller was healthy and gave way
  because its operator log was unsynced), `failover` (the other controller died or was cut off:
  the one to alarm on) or `start`, followed by `(cold: why)` when the
  takeover was cold. `naut redundancy status` and the takeover's audit
  entry name the same cause. These metrics are in every NBIRTH, and in an
  NDATA when one changes. A tag of the same name is not published.
- Store-and-forward stays on each controller. Values the old leader
  buffered while the broker was down are sent only if that controller
  leads again. `bdseq-file` and `store-forward-file` are on each
  controller's own disk.

Each controller also needs, in its environment (`/etc/nautilus/env`
under `naut deploy`):

- `NAUTILUS_NODE`: `a` or `b`, which of the two it is. **It differs per
  box**: never copy one controller's env file to the other unchanged;
- `NAUTILUS_PEER_TOKEN`: the secret every peer and witness request
  carries, the same on all three boxes. It also keys the pair's peer TLS
  (below), so it must be at least 32 characters: `naut redundancy
  new-pair` draws 64 random hex digits, and `naut run` refuses a shorter
  one. Length is not randomness: a 32-character phrase passes the check
  but is far easier to guess, so use what `new-pair` draws;
- `NAUTILUS_CLUSTER`: the pair's cluster ID, the same on both
  controllers (the witness keys each pair by it as they first vote);
- `NAUTILUS_PEER_LISTEN` (optional, per box): the address its peer port
  binds, when its `peers:` entry is not an address it has (NAT, mapped
  container ports). Unset, it binds its `peers:` entry.

Each controller's tag API is reached on its `peers:` host, at its own
API port; the two ports may differ. The leader announces its port to
the standby in the peer handshake, and the standby forwards API writes
there. Until the standby has heard it (the first second or so after a
start, or from a peer running an older release), it answers reads
itself and refuses writes, saying no leader is known. A standby that
started before its peer asks again within a lease or so of the peer
coming up; while the peer stays unreachable it asks less often, up to
every 16 leases (at least 5 s).

A forwarded request has deadlines: 2 s to connect to the leader (then
the standby waits for the next leader and sends it there, since the
leader never saw it), 2 s for a TLS handshake, and 2 minutes for the leader
to start its answer. A leader that takes a request and never answers
gives the client a `502 leader unavailable` after 2 minutes; the request is
not sent again, because the leader may have applied it. A live stream
is not cut: the deadline covers only the start of the answer.

#### The takeover hold

After a cold takeover the program starts over. Its first scans may
compute outputs it is not ready to send: a sequence that has not found
its step yet, a PID with no history. The takeover hold keeps the new
leader's outputs from the field until the program says they may go.

```yaml
redundancy:
  # ...
  takeover-hold:
    release: OutputsReady   # a BOOL state tag; the program sets it TRUE
    max: 5s                 # alarm time; default 5s, at most 1m
    on: cold                # cold (default) or always
    on-max: hold            # hold (default) or release
    safe:                   # optional: written when the hold starts
      Pump1Run: false
```

While the hold holds:

- The program scans as usual. Inputs are live, and `TAKEOVER_HOLD()` is
  TRUE.
- Nothing goes to the field. No output is pushed to any driver, a
  `WRITE` is refused (it reports `ERROR`), and the drivers forget what
  they sent before, so no keep-alive re-sends an old value. The field
  keeps the old leader's last values, or does what its comm-loss
  setting says.
- The `safe:` values are the one exception. They are written when the
  hold starts, and again whenever the driver asks for its outputs (after
  a reconnect, or a driver swapped in); a Modbus `rewrite:` keep-alive
  re-asserts its safe value. If one has not reached its device 2 seconds
  after it was written, the hold raises an alarm. Only Modbus writes safe values for now;
  `naut check` refuses a `safe:` value on another driver.
- Alarms keep evaluating and paging: outputs are what the hold stops.

The program releases the hold by setting its release tag TRUE. Its
outputs go out on that same scan, every one of them. The hold sets the
release tag FALSE when it starts, so a TRUE carried from the old leader
does not release it at once. Only the program may set the release tag:
a write from the HMI, the API or OPC UA, and a force, are refused.
`naut check` refuses a release tag that is an input, an output, a
setpoint, retained, bound to a driver, or not a BOOL.

**When it holds.** With `on: cold` it holds after a cold takeover, and
after a hot takeover from a leader that was still holding. With `on:
always` it holds after every takeover. It never holds on a start: a
controller that restarts with its peer away starts as usual, and
`FIRST_SCAN()` covers its start-up code. That includes a controller
restarted in the middle of a hold: its restart is a start, and does not
hold. A hold passed on by a hot
takeover keeps its age, so moving the lead does not restart its alarm
time.

**At max.** When the hold has held for `max`, it raises an alarm and
**stays held**. The alarm stays raised until the hold ends, and the
journal gets a reminder every further `max`. Nobody controls the outputs in that time, so act on it: fix what
keeps the program from releasing, or release by hand:

```sh
naut redundancy release-hold
```

The command needs the redundancy permission. It is journalled under
your name (`redundancy.release-hold`), and a standby forwards it to the
leader. `on-max: release` makes the hold release by itself at `max`
instead, with the alarm. That trades a program that is not ready for
outputs that are not stuck: choose it only when sending the program's
outputs is safer than holding them.

**Write the logic for it.** The logic scans while nothing goes out, so
it moves on without the field following: integrators wind up and
one-shots fire. Gate them on `TAKEOVER_HOLD()`. The hold is on
`GET /api/cluster` (`stream.takeoverHold`), in `naut redundancy status`,
a warning while it holds, and in the journal
(`redundancy.takeover-hold`: start, max, release and who released). The
alarms at max and for a safe value not delivered are system alarms,
raised when the project has an `alarms:` section.

#### Planned switchover

To move the lead to the standby on purpose (before servicing the
leader, say), run on either controller:

```sh
naut redundancy switchover
```

The standby takes over hot from the leader's last scans, with no seam
in the program's state, and without waiting for the leader's lease to
run out, which is what a failover must do. In order:

1. The command is refused, saying why, unless the standby is ready:
   it is current (it has acknowledged the newest state images, as
   `PEER_READY()` says), it may lead, and its I/O is healthy (no field
   driver in error, degraded, offline or still connecting), and it
   reaches every field device this leader reaches: each driver
   connected here must be connected there too. A driver the standby
   cannot see without taking over (an EtherNet/IP or IO-Link connection
   that only the leader opens, shown as `waiting`) is not compared. The
   refusal names the drivers the standby does not reach. The leader must
   hold no force and no takeover hold.
2. Each task on the leader finishes the scan it is in, sends that
   scan's outputs, and stops. For that moment, writes from the HMI, the
   API or OPC UA, forces, substitutes, SFC commands, online edits and
   IO-Link parameter writes are refused with "switching" (HTTP 503 with
   `Retry-After`); write again on the new leader.
3. The leader sends a final state image of those last scans, and waits
   for the standby to acknowledge exactly that image.
4. The leader resigns: it stops sending, lets every write already on
   its way finish, and tells the voters. The standby takes over at once.

Until step 4 the switchover can still be called off: if the standby
does not acknowledge the final image within a quarter lease, or a scan
does not finish in that time, the leader goes on leading with nothing
lost, and the command says `aborted`. Once the leader resigns there is
no going back. If a write on its way does not finish within half a
lease, the leader tells the voters nothing, and the standby takes over
when the lease runs out, as after a failover; the command says
`failover`.

**How long the field goes without a write.** The gap between the old
leader's last write and the new leader's first is about the fence
margin (`net-delay` + `send-margin`, 70 ms by default), plus the
standby's election once it hears the resign, plus up to one scan period
of the fastest task. The election is almost all the voters' durable
write of their grant to the standby (two fsyncs each, made before they
answer; about 16 ms on the bench's storage, and slower on a slow SD card
or eMMC), so the disk the voters write to shows in the gap. On a bench pair of containers on
one host, with a 20 ms main task, 100 switchovers at each of a 500 ms
and a 1 s lease measured a gap of 74 ms at best, about 94 ms typically
and 126 ms at worst (113 ms at 1 s); a device that hangs on a write
adds a few milliseconds. On a slow disk the election waits for the
standby to ask again: with every voter write slowed past an eighth of
the lease (94 ms at 500 ms, 188 ms at 1 s), 100 switchovers at each
measured a gap of 169 to 193 ms at 500 ms and 268 to 307 ms at 1 s.
A voter's disk that stalls stretches the gap by as long as the stall:
the standby leads once the write finishes, and a switchover is designed
for a voter's write that finishes within seven eighths of the lease
(437 ms at 500 ms). The acceptance target is a quarter lease for
that bench program: met at a 1 s lease; at a 500 ms lease (target
125 ms) missed by up to 1 ms on the bench program, once in 100 runs on
a heavily loaded host, still far below a failover, which waits out the
lease. A pair on a fast, quiet LAN may lower `net-delay` and
`send-margin` to shorten the gap; the trade is that a write that takes
longer than they allow to arrive may land after the standby has taken
over. The defaults stay as they are.

Alarms keep paging across a switchover: a page on its way when the
leader resigns is sent all the same, and the new leader pages the
alarm's level again, so a page may arrive twice, but is never lost.

The command needs the redundancy permission, is journalled under your
name (`redundancy.switchover`, with how long each step took), and a
standby forwards it to the leader.

#### Failback (opt-in)

A pair runs on whichever controller leads: after a failover the lead
stays with the standby that took over, even once the other controller
is back. If one controller should lead whenever it can (the one wired
to the panel, say), name it:

```yaml
redundancy:
  failback:
    prefer: a      # a name under peers:
    after: 5m      # default 5m; at least 10 leases
    max: 3         # default 3
```

When `a` has been ready to take over for `after` without a break, the
other controller runs a planned switchover to it, hot, as above.
"Ready" is everything a switchover checks (current, may lead, healthy
I/O that reaches every device the leader reaches, no force, no takeover
hold): any moment it is not ready starts the wait again. Both
controllers must name the same `prefer`: a manifest deployed to one of
them only is refused, saying so. Failback needs a `retain:` section,
where its state is kept.

- **A manual switchover away from `a` suspends failback.** Moving the
  lead off the preferred controller on purpose (to service it) must not
  be undone behind your back. `naut redundancy status` and
  `/api/cluster` say who suspended it and when. Resume it with
  `naut redundancy failback resume`; `naut redundancy failback suspend
  [<why>]` suspends it by hand. Both need the redundancy permission, are
  journalled (`redundancy.failback`), answer once the change is saved
  to the leader's retain store (the standby gets it with the next state
  image, a moment later), and a standby forwards them to the leader.
- **Ping-pong stop.** If `a` fails over back to the other controller
  within `after` of a failback, `max` times in a row, failback stops
  itself: it is suspended, the system alarm `nautilus.failback-stopped`
  is raised (it pages like any alarm), and it stays stopped until an
  operator resumes it. A failback that holds for `after` resets the
  count.
- **Where its state lives.** The suspension and the count are kept in
  the retain store and carried in the state stream, so they survive a
  takeover and a restart. If a controller takes over cold on a retain
  store it cannot read, it cannot know whether an operator suspended
  failback, so it suspends it, with a warning, until resumed.
- Every failback is journalled (`redundancy.failback`, with how long
  `a` had been ready and the switchover's outcome); a switchover that
  does not hand over is journalled as an error, and the wait starts
  again.

#### Commissioning a new pair

1. **Draw the pair's identity**, on any machine, before anything runs:

   ```sh
   naut redundancy new-pair --dir ./pair-env
   ```

   It writes `a.env`, `b.env` and `witness.env` (mode 0600), making the
   directory if it is missing, and prints
   their paths and the cluster ID, never the token. It refuses to write
   over an existing file. Copy each file to its box's `/etc/nautilus/env`
   and delete the copies here: `NAUTILUS_PEER_TOKEN` is the pair's shared
   secret. (`--print-secrets` prints all three to the terminal instead,
   and writes nothing.)

   `new-pair` writes no `NAUTILUS_TOKEN`. Without an `auth:` block,
   `commission` needs `NAUTILUS_TOKEN` on the controllers (the same value
   on both) and in your shell. Add the same `NAUTILUS_TOKEN=...` line to
   `a.env` and `b.env` and keep the token for step 3.
2. **Start** both controllers and the witness. A new pair waits for the
   operator: it elects no leader until it is commissioned.
3. **Commission**, from your machine, pointed at either controller:

   ```sh
   export NAUTILUS_TOKEN=...   # or a personal access token under auth:
   naut redundancy --url http://192.0.2.11:8080 commission
   ```

   Without `--url` (or `NAUTILUS_URL`) it talks to `localhost:8080`, so
   run it that way on a controller only.

   Every member must answer, and neither controller may have been
   commissioned before. A member that started less than a lease and a
   quarter ago can't answer yet: run it again a moment later. It takes
   the witness's incarnation and a floor above every term the three
   members report, and prints the pair's leader once one is elected.
   It needs the `redundancy` permission (administrator by default)
   under an `auth:` block, else `NAUTILUS_TOKEN`; it is journalled as
   `redundancy.commission`, accepted or refused.

The witness can't tell a new pair from one whose **two controllers both
lost their state**: commission would go ahead there too, with its floor
above every term the three still report. A term the two controllers
granted each other while the witness was down is lost with both files,
and no command can know it, the re-commission below included. That is
safe: a term is held only by a controller's running process, and both
controllers lost their files, so neither still runs under one. Both
controllers losing their state is exactly the case where only an
operator can commission the pair again.

#### Re-commissioning a controller by hand

A controller that lost its state normally re-adopts from the other one
within seconds: 1.3 s after it is back, 2.5 s at most, at a 2 s lease
(it scales with the lease; the other controller takes it once its previous process has
gone quiet there for a lease and a quarter, so a wiped old box switched
on beside its running replacement is not taken). When it can't (the alarm says "re-commission by hand":
the other controller is down too, or its witness incarnation is gone),
run on it:

```sh
naut redundancy recommission
```

Without `--floor` it changes nothing and prints the evidence: the
highest term each member knows, and a floor above them all. Then:

```sh
naut redundancy recommission --floor <n>
```

The floor must be above every term a member that answered knows (not
only this controller's: one that lost its file knows little). A member
that did not answer is named; the floor must then also be above any term
it ever used. The witness must answer. `--incarnation` is the witness's
current one, the default. A controller that reports
`redundancy.box-changed` needs `--box-replaced`: you replaced its box,
it is not a copy of a running controller. Each flag is named in the
journal entry (`redundancy.recommission`).

Recommission also refuses while the other controller's voter or the
witness heard another process of this controller's name in the last
lease and a quarter: the box that replaced this one is running (an old
box wiped and switched back on), and re-commissioning would make two.
If the other box is the member, switch this one off. Right after naut
restarts on this box, its own previous process counts too: wait a few
seconds and run it again. A member that doesn't answer can't be asked: the command
says so ("not checked: b did not answer ..."), and the journal entry
records which members answered. Then check by hand that the old box is
off before you go on.

The voter state, `quorum.state`, lives in the systemd state directory
(`/var/lib/nautilus` under `naut deploy`) or in `redundancy: state-dir:`.
Every `naut deploy` step keeps it, and a backup never contains it:
restoring a voter's state from an old file, the witness's included, is
not supported. A witness restored from a file older than the last
`recommission --from-spare` doesn't know that command's fence, and the
replaced box could lead beside it in a split. If the witness's state is
lost, rebuild it (a new incarnation, which learns the fences from the
controllers). It
records which controller wrote it, and on which box (its machine-id and
the network cards the pair's links use): a controller refuses to start
over the other one's file, and a file from another box is treated as
lost. So a **cloned disk or VM** starts uncommissioned and never votes,
and says so (`redundancy.box-changed`).

**Replacing a controller's network card, or migrating it** to other
hardware, is fine while the **other** controller is healthy: the changed
one starts uncommissioned, reports `redundancy.box-changed`, and
re-adopts from the other within seconds. If it stays uncommissioned
while the other controller is up, it is a copy of a controller: stop it.
**Never change both controllers at once**: both would start
uncommissioned, and only an operator can re-commission the pair.

**Cloning a controller is unsupported.** Build a second or replacement
controller from a fresh install, never from a copy of the first. If a
clone does run, here is what the pair does.

A clone that keeps both the original's machine-id and its network card's
MAC address passes the box check. The voters catch it instead (#1029):

- Each vote message carries the promise its sender's voter has made, and
  every voter notes the boots it hears under each name.
- A name heard under two live boots gets no new grant.
- A voter that hears **both copies running at once** (each keeps
  sending after the other has started) **marks** the name. The mark stays
  until it is cleared: a marked name gets no new grant from that voter, and
  its vote counts for nobody that voter's controller counts.
- A controller told it is marked stops campaigning, and its own voter
  grants the other controller nothing new. Only the voter that marked it
  can lift that, and only while that voter has not restarted.
- `redundancy.duplicate-member` is raised by the voter that marks it,
  naming the duplicated controller ("two processes claim to be `a`: this
  voter heard both running at once"). A controller that is marked logs
  `redundancy.duplicate-marked`.

So **there are never two leaders once a voter has heard both copies
running**, also when a later split separates them, or heals one copy back
first, and also when **any one** member restarts inside such a split
while the copy still runs. In the simulator, which also lets the other
controller's votes reach the copy, that held in 48,000 split runs with one
member restarting, and in 21,600 with two members restarting. Only the
single restart is claimed.

A plain restart, and `naut deploy`'s update or rollback, never marks
anything: the old process is gone before the new one starts.

**Marks survive restarts.** A member writes a mark into its
`quorum.state` right after it tells the marked controller, so members
restarted inside a split, while the copy still runs, still hold it when
they come back. Before marks were kept, such restarts made the voters
pick again, and often picked the copy: the **real** box went spare in
307 to 348 of 3,600 simulator runs where the peer and the witness both
restarted within two seconds of the clone's start, and 309 of 3,600 with
the peer and the witness alone. With marks kept, 0 or 1. A member that
crashes between telling the mark and writing it (a few milliseconds)
forgets it: the controller it held stays held, and the clear below frees
it.

**A running clone costs redundancy, not the leader**, until the network
also fails:

- **With no other fault the pair keeps a leader.** A clone of the healthy
  leader costs no takeover. If a controller restarts or the leader's scans
  hang while the clone runs, the other controller takes over within a
  takeover's time.
- **During a split with a clone, usually nobody leads.** If a cut
  separates the clone from its original, or one of the pair's own links
  (A–B, A–witness or B–witness) fails while the clone runs, usually
  neither side can lead until the cut heals and the marks are cleared.
  Never two.
- **After a mark, a witness outage or a cut leaves no leader until the
  mark is cleared**, even once the clone is stopped: the controller that
  still leads needs both voters that are not marked, and a marked
  controller can't take over.
- **Operator writes that go through the operator-intent log are refused**
  (substitutes, alarm acknowledgements and shelves) while a copy runs in a
  member's place or a spare stands in for one: neither the copy's log nor
  a silent spare's counts, so the leader has too few copies that count.
  Control goes on; those writes come back once the member is a member
  again (the copy stopped and the original back, or the spare made the
  member with `recommission --from-spare` and restarted).
- **A restart doesn't clear a mark.** Each member writes its marks into
  its `quorum.state`, so a mark outlives restarts, upgrades and `naut
  deploy`, also a mark made by mistake (below). Only the clear-duplicate
  command ends it.

With no leader, no controller drives outputs. The drivers stop asserting
them, so each device's communication watchdog sees the silence and puts
that device in its own safe state, as for a hung scan (above). An output
on a device with no communication watchdog keeps its last value.

**The no-leader alarm.** With no leader neither controller scans, so the
alarm engine evaluates none of the project's alarms and pages nobody.
One alarm is the exception here: `nautilus.pair-leaderless` (critical, class
`system`), in a project with an `alarms:` section. A controller raises
it four leases after it last saw a leader, and it pages through the
escalation policy that matches it.

- **One controller pages it:** the one whose name sorts first (`a`).
  The other pages too unless `a`'s last hello said that `a` raises it
  and its last page went out on every channel that reaches people. So `b` pages when `a` is down, cut off from
  it, a spare, on a release without this alarm, or failing to send. A
  cut between the two pages twice; nothing leaves it unpaged.
- **Nobody acknowledges it:** nobody can act on the plant through a pair
  with no leader. It walks every level of the policy until a leader is
  seen, then ends. Its pages carry no acknowledgement link or code.
- **Both HMIs list it.** With no leader each controller answers its own
  screens, so `b` lists the alarm too while only `a` pages it. It cannot be
  acknowledged or shelved there. The HMI's alarm journal has rows for it
  only when the project's journal has a sink (`file` or `postgres`).
- **Not raised** by a controller that is not commissioned (a pair being
  set up), by a spare, or by a controller cut off from a peer that leads
  (the witness says, for three leases running, that it keeps renewing
  the peer's lease).
- **A rolling upgrade** keeps it quiet while the two releases read each
  other's vote frames. Across a vote protocol version that does not (no
  release has shipped the vote protocol yet), the upgraded standby sees
  no leader and pages.

**The copy makes itself a spare.** Once both other members have marked
the name, each tells it which process it holds as that member: the one
it heard **first**, among those still sending. A process of that name
the members first heard only after they marked it (the original,
restarted beside a running copy, or a copy restarted before it went
spare) is told nothing, and stays held. A member that restarted tells a copy it is a spare only once it hears
the process it holds send again. A copy that both other
members name another process for a full lease writes "spare" into its
`quorum.state` and goes silent: it no longer votes, campaigns, probes,
answers the other controller or takes part in the operator-intent log,
its tag API refuses writes (it knows no leader), and its `/api/cluster`
says `duplicate of a - spare`. It also raises `redundancy.spare`, at the
decision and every time it starts again. A spare stays one across
restarts and a box change: only an operator turns it back.

- In the simulator, a clone that came up beside a running pair went spare
  in every run, 3.4 s after it started on average and 4.0 s at most (2 s
  lease). The original never did, also with 30 to 80% message loss on
  its links. A real controller never went spare where a restart's late
  messages marked it by mistake on one member: one member's word is
  never enough, it takes both.
- **"First" means who was running first, not which box is real.** The
  pair can't tell a copy from its original. A copy that boots together
  with its original (a site-wide power cycle), comes up while the
  original is down, or is heard before the original's restart within
  about a second of the copy's start, may keep the name, and the
  **real** box then goes spare: 87 of 300 same-time boots in the
  simulator, and 300, 257 and 3 of 300 with the original restarting a
  quarter, half and one second after the copy started (none later).
  Never both: the other copy carries on held, as above.
- **A leader is never demoted under its own lease.**

What a spare costs:

- **If the process the voters hold dies while the spare runs**, the pair
  runs on the other controller and the witness alone until an operator
  acts: redundancy is lost, not the leader.
- **After a spare, one controller leads on two members until the marks
  are cleared.** The copy goes quiet before any split can take the
  original's lease, so the original keeps leading, while the member that
  marked it gives it nothing new. One more fault (the witness down, or a
  cut) then leaves no leader until the marks are cleared.

**What to do:** the alarm names the duplicated controller ("two processes
claim to be `a`") and the member that raised it.

1. **Stop the copy, and confirm it is down**: powered off, or its process
   ended. Unplugging its cable, pausing or suspending a VM is not stopping
   it: it comes back as the same process.
2. **On either controller, run the clear:**

   ```sh
   naut redundancy clear-duplicate a --copy-stopped
   ```

   `--copy-stopped` is your word that step 1 is done, and the audit
   journal records it under your name (`redundancy.clear-duplicate`). The
   command then:
   - **checks every member** (this controller, the other one and the
     witness). All three must be up (a member that started less than a
     lease and a quarter ago can't answer yet: try again shortly; one that
     is down must be brought back first: it keeps its marks on disk), and
     together they must hear **one**
     process named `a` in the last lease and a quarter. Otherwise it
     clears nothing and says who is silent, or who still hears two. One
     member alone can't tell: a split can put the copy where one member
     hears it and the original where another does. So the members' answers
     are taken together;
   - **clears the mark at each member**, each checking its own voter again
     first. Each member also keeps the process the check heard and sets
     aside every other process of that name any member knew, on disk too.
     If one of those comes back (a copy that was only unplugged, paused
     or hung after all), its first message, or its first answer to the
     other controller's vote, marks the name again before that counts
     for anything, whichever member it reaches. If no member hears any process of
     the name, there is nothing to keep, and the clear is refused: start
     the real controller (or heal its links), then clear;
   - **checks again a lease later** and prints what each member says. A
     mark that came back, or a second process heard by any member, means a
     copy still runs.

   The controller that was held campaigns again on its own: **no restart,
   no hand-over.** If a member couldn't be reached during the clear, it
   keeps its mark (never worse than before) and the command says so: run
   it again once that member answers.

`naut redundancy status` shows what this controller's voter marks, and
whether this controller is held or a spare. The same is in `GET
/api/cluster` (`marked`, `held`, `spare`).

**Who may run it.** Under an `auth:` block, the `redundancy` permission
(`administrator` by default). In a browser session it asks for your
password again, like the other elevated actions. A personal access token
or `NAUTILUS_TOKEN` counts as fresh, so on the command line it is the
role alone. While nobody leads, signing in through a browser waits for
an election, so use the command line with a token then. Without an `auth:` block, only `NAUTILUS_TOKEN` will do, as a
bearer token. These commands decide which process the pair counts as a
member, so a same-origin request with no credential is refused, unlike
other writes. The command line reads the credential from
`NAUTILUS_TOKEN` or `--token-file`, never from its arguments.

**Restarts don't clear marks**, since they are kept on disk: the command
is the only way. Each clear also raises a number the members keep for
that name, so a member that comes back without the mark (wiped, rebuilt,
restored from a backup, or a copy of one) can't end a hold by forgetting
it; only a clear does, and every clear does, also when one member is
behind. Once a member has marked or cleared a name, it keeps that record
(the number, and the processes the clear set aside) in a newer
`quorum.state` format, also after the clear. An earlier release refuses
to start on that file and says how to go on: move the file aside, and
that member starts uncommissioned and re-adopts from the other
controller (the witness, as a new incarnation the controllers adopt).
Its records go with the file, so do that only with the copy stopped.

In the simulator (two-second lease, 300 runs for each of eight split
shapes):
- **No clear gave two leaders**, also when it reached only one or two of
  the members.
- **Cleared once the split had healed and the copy was stopped**, the pair
  was never without a leader on average, and for 0.7 s at most. The
  restarts, measured the same way, left it without one for 3.2 to 4.5 s on
  average, and 5.3 s at most.
- **Cleared during the split**, the longest time without a leader after
  the split healed averaged 0.1 to 0.5 s (1.0 s at most). A clear that
  reached only some members averaged up to 1.5 s (4.0 s at most).
- **With the copy still running behind a split** (step 1 skipped), the
  check refused every clear. Asking each member alone instead let
  through clears that gave two leaders in 7 of 300 runs.
- **With the copy only cut off at the clear** (unplugged, not stopped)
  and coming back later into a split, no two leaders in 3,000 runs: its
  first message marked it again. Without that, 26 of 500, more than the
  restarts' 25.
- **With the copy only paused, or its scans hung, at the clear**, and
  coming back straight into a split beside the other controller: two
  leaders in 4 of 1,000 runs (paused) and up to 13 of 1,000 (hung), for
  36 ms to 0.8 s, against 56 and 57 of 1,000 with the restarts. Until the
  copy's own first message arrives, its voter's answers can still count
  for the other controller. This is why step 1 means powered off or its
  process ended.

**When a spare is involved:**

- **The spare is the copy** (`redundancy.spare` on a box that is not the
  real controller) and the real controller still runs: stop the copy,
  and keep it stopped. That is step 1 above.
- **The spare should become the member**: the real box made a spare
  because its copy ran first, or a copy you mean to keep in place of a
  dead original (on the original's addresses). First stop the controller
  the other members hold under that name, confirm it is down (powered
  off, or its process ended), **and keep it from starting again**: leave
  it off, or wipe its disk. Wait a lease and a quarter, then run on the
  spare:

  ```sh
  naut redundancy recommission --from-spare --copy-stopped
  ```

  `--copy-stopped` is your statement, journalled under your name. On top
  of it, the other controller must be a commissioned member (the spare
  re-adopts from it), and its voter and the witness must both answer and
  both hear no process under that name, else nothing changes. The
  command then clears the name at both, keeping no process: every
  process of that name they knew, the one they held included, is set
  aside, so if it was only cut off or paused it is marked the moment it
  is heard again. Last, it fences the name at both: from then on they
  refuse the state the stopped controller carries on its disk, at any
  term. It moves this box's `quorum.state` aside
  (`quorum.state.previous-spare-<time>`). Then **restart naut on the
  spare**: it starts uncommissioned and re-adopts from the other
  controller within seconds, as after a network card change, and is a
  standby again. A spare answers no other command; its only messages are
  these requests.

  If the command prints **INCOMPLETE: the peer is fenced, the witness is
  not**, run it again: nothing was moved aside, and the box is still a
  spare. Until it completes, the stopped controller's state is refused
  at the other controller only, so if it runs after all it can still
  lead with the witness.

  If the stopped controller is switched back on later with its old disk
  anyway, both other members refuse it, even inside a network split
  where neither hears it beside the member. It raises
  `redundancy.superseded`: *this box's state is from before a was
  replaced (recommission --from-spare): it can no longer vote*, and stops
  campaigning. The other members keep that refusal even if one of them
  later loses its own state file. Wipe its state (move its `quorum.state`
  aside) **only with the network whole**: wiped, it starts as a copy of
  the member, is heard beside it and made a spare. Started inside a
  network split that later moves, where the witness and the other
  controller hear it beside the member for less than half a lease, it
  is a copy the members can't always catch in time (see "What the
  voters can't catch" below). Or keep it off.

Do not run an older naut release on a spare. A release before the spare
can't read the spare's `quorum.state`: it sets the file aside and starts
uncommissioned, so the box would forget it is a spare. It can't vote with
the newer pair (`redundancy.version-mismatch`: the vote protocol changed
with the spare), and that is the only thing that keeps it out. From this
release on, naut refuses to start over a `quorum.state` written by a newer
release, and says to run that release. A controller that is not a spare
writes the same file format as before, so it can go back to an earlier
release.

**What the check costs:** one more vote round, at most, on a takeover
after the leader dies. That is at most 0.95 s plus one round trip
between the controller and the witness at a 2 s lease, 0.48 s at the
default 1 s (`MaxRho × lease + 3/8 × lease + RTT`). In our measurements
at 2 s it came to 0.3 s at worst on a LAN, 0.6 s with 100 ms links, and
1.2 s with links near the largest delay a 2 s lease allows.

:::danger[What the voters can't catch]
- **A clone booted on the far side of a split that already exists** is
  never seen by a voter that knows the original. Only the box check
  stops it, so it is caught only when the clone's machine-id or MAC
  differs.
- **A split within about a second of the clone's start**, before any
  voter has heard both copies running, leaves nothing marked either.
  For a controller's old box switched on again after `recommission
  --from-spare` with its disk wiped, the window is under half a lease
  (1 s at the default lease), and only in one shape: the replacement
  leads with the witness while cut from the other controller, the old
  box reaches both for under that window, then a split leaves it with
  the other controller alone. In the simulator that gave two leaders in
  up to 147 and 79 of 1,000 runs at an eighth and a quarter of a lease,
  and none from half a lease. Every other shape the simulator sweeps is
  caught (none in 1,000 runs each): the old box heard at the witness
  alone for an eighth of a lease to two, then moved to the other
  controller's side of a split, with the replacement leading or not,
  and the mirror, the replacement cut from the witness. Keep the old box
  off, or wipe it only with the network whole. In
  the simulator (2 s lease) that gave two leaders in 52, 21 and 1 of
  3,600 runs with the split in the first, second and third half second
  after the clone started, and none later.
- **A member that crashes between telling a mark and writing it**, or
  whose disk is wiped, forgets the mark: until it marks again, it
  counts the copy as a member. In the simulator, with the disk slowed to
  0.3 to 1.5 s per write and both voters crashing inside that window,
  that gave two leaders in 13 to 24 of 300 runs (22 to 29 when marks
  were not kept at all). Real writes take milliseconds.
- **A message delayed past a quarter of a lease** (beyond the delay a
  lease allows) from a controller that has just restarted can mark that
  controller by mistake. It costs that
  controller's redundancy until the mark is cleared (a restart no longer
  does), never the leader.
  Late to one member, it never makes that controller a spare: that takes
  both other members. Late to **both**, by more than about 1.25 leases,
  the restarted controller can go spare: in the simulator 0 of 300 up to
  a lease late, 24, 150 and 299 of 300 at 1.25, 1.5 and 2 leases. Then
  that box is silent until an operator acts; the other controller leads.
  A controller resets its peer connections when it closes them, so an
  exiting process's unsent messages die with it rather than being
  retransmitted after a link outage: this takes more than a lease of
  delay inside the network itself.
- **A copy that boots with its original, or while the original is down**,
  may be the one the voters hold, and then the real box goes spare (see
  above).

Stop a clone as soon as `redundancy.duplicate-member` names it.
:::

Operator intent (substitute starts, stops and acknowledgements, alarm
acknowledgements and shelves) goes through a log with **three copies**:
one on each controller and one on the witness. A change is made once two
of the three hold it, so a takeover keeps it, even after the leader
died: the new leader catches the log up from the witness before its
first scan. **With one controller down,** the other keeps controlling
the plant and operators can still start, stop and acknowledge
substitutes and acknowledge and shelve alarms. **With both the other
controller and the witness down,** these are refused with
"operator-intent log has no majority: neither the other controller nor
the witness answers" until one of them returns; a substitute's expiry
still happens on time. A change sent just as a copy went away can be
answered "outcome unknown": it may still take effect, so re-read before
sending it again. The journal records it with result `unknown`. If the
controller that answered later sees that change in the log, it adds an
`oplog.resolved` entry: `detail.resolves` names the unknown entry and
`detail.action` its action. `detail.outcome` is one of:

- `committed`: the log has it and this controller applied it in order.
  That doesn't prove it took effect: an alarm engine or the runtime can
  still refuse it when applying it. Read the state.
- `lapsed` (result `refused`): committed too late, so it was never carried out.
- `stays unknown (evicted)`: the controller stopped tracking it.

It does that only on evidence. These stay `unknown`:

- a change that never commits;
- one whose controller restarts first;
- a substitute start sent without a `requestId`;
- a start retried with the same `requestId` while the first is still tracked (both stay unknown). An operator's alarm acknowledgement or shelve
that lapses is journalled as `alarm.lapse`, one entry per alarm, under
the operator's name.

The log is never compacted (not built yet, #1455). Every copy reads all
of it at start and keeps it in memory: about 225 bytes per entry on disk
and 0.5 MB per 1,000 entries in memory (measured on x86-64 and arm64).
A busy plant, two consoles at ISA-18.2's manageable alarm rate, writes
about 2,400 entries a day: in a year about 870,000 entries and 470 MB
of memory. Size each controller and the witness for the years it will run.

Each change in the log carries who made it (`user:alice`,
`token:historian`), so the journal names the same principal whichever
controller carries it out. During a rolling upgrade a controller on an
older version drops that field. Changes it passes on are then journalled
under the operator's display name.

A copy counts only once it is known to hold everything committed
("synced"). A controller whose copy was lost (its file deleted or
damaged, a disk replaced, a cloned disk, which is moved aside) starts
**unsynced** and says so in `GET /api/cluster` (its `log` block) and on
the dashboard's banner. An unsynced controller still takes over when it
must, so control never waits for operator data, but while it leads,
substitute and alarm changes are refused with "operator log not synced",
and its takeover carries nothing from the log (as below). It syncs as
soon as both other copies count (answer, synced), or, if it was not
leading, at the leader's next heartbeat. While the other controller is reachable and
synced, an unsynced one doesn't campaign; if it leads and can't catch up
while the other is synced, able to lead and able to sync the others (a
vouch of its own pending, or another copy that counts), it hands the
lead over (`yielded to a: own operator log unsynced, a synced and able to
sync the others` in `GET /api/cluster`), at most once every 10 minutes.
The takeover that follows has the cause `yield`. While one of the two runs
a build before this one, it is still called a `failover`.

**A synced controller alone among the copies can't decide either.** If
both other copies were lost (the other controller's and the witness's),
changes committed while it lagged may have been on them, so it leads
read-only and says "operator log read-only: no second counting copy".
Bringing back a copy that still holds its log ends it; otherwise the way
past is a person's decision: `naut redundancy vouch` (below).

**A new pair's logs are vouched for at commissioning.** All three copies
start empty, so none is synced yet: `naut redundancy commission` vouches
for the copy of the controller it runs on, and its first takeover
syncs the other two (it waits until every copy answers). A vouch is
refused while any other copy doesn't answer (it may hold entries the
vouched one lacks: bring it back, or rebuild it), when a copy that
doesn't count holds a later log (its entries would be lost; named in the
refusal), and for a copy that was lost (re-commission the other
controller instead, or accept it: below). **A refused vouch never stops
the re-commission:** the pair is commissioned and controls the plant, its
log stays read-only, and `GET /api/cluster` says why. A later log on a copy that counts is no
refusal: it is taken. So if both controllers lose their disks while the
witness's copy is whole, re-commissioning one brings the witness's
entries back. Logs from before this release need no vouch.

#### Accepting a lost operator log: `naut redundancy vouch`

When the log stays read-only and the copies that would end it can't come
back (a box dead for good, a witness rebuilt, a disk lost on both
controllers), a person decides what is lost. Run on the controller
whose copy you keep:

```sh
naut redundancy vouch
```

It changes nothing in the election. It prints each copy (does it
answer, does it count, its last entry), what accepting would lose, a
short digest of that picture, and the exact command that accepts it,
for example:

```
operator-intent log copies:
  this controller  counts; last entry term 7, seq 41
  controller b     DOES NOT ANSWER: connection refused
  the witness      not synced (does not count); last entry term 0, seq 0
would be lost: controller b does not answer: it may hold entries this log lacks; ...
picture digest 3f9c0a17be. If that loss is acceptable, run on this controller:
  naut redundancy vouch --accept-loss=3f9c0a17be
```

- `--accept-loss=<digest>` accepts what the other copies may hold: a
  copy that doesn't answer, a later log that doesn't count, or every
  other copy lost.
- An override needs one other copy answering. With both the other
  controller and the witness silent, the catch-up refuses ("a loss
  accepted with every other copy silent would leave the new history on
  this copy alone"): bring one back or rebuild it (a rebuilt witness
  answers), then vouch again. Alone, the controller could commit nothing
  anyway.
- `--accept-lost-log=<digest>` accepts that this controller's own log was
  lost (`oplog-lost`). With the witness's copy whole it gets the
  witness's entries back.
- The acceptance is for that picture only. If the copies changed since
  it was printed, the command refuses and prints the new one. If, when
  this controller next catches up as leader, a copy that answered is now
  silent (or holds more than was shown), the catch-up waits and says "not
  what was accepted: naut redundancy vouch again". Running `vouch` again
  prints the new picture to accept.
- A vouch holds until naut next restarts on that controller. If it
  restarts before the vouch was used, the copy stays synced, but you
  vouch again against the picture as it is then.
- **A new pair restarted before its first catch-up.** If a controller
  restarts between commissioning and the first catch-up, its log is
  read-only and the banner says to run the plain `naut redundancy
  vouch`. With every other copy answering, none lost or started over
  another log that held entries, every copy at history 0 and every log
  empty, no copy shows anything to lose, so the plain vouch goes ahead
  with no `--accept-loss`. If any condition fails, it refuses and names
  which (a copy that doesn't answer, a lost log, a log set aside, a
  history, a log holding entries), with the picture to accept. A copy
  wiped outright shows nothing: only use the plain vouch on a pair you
  know never wrote.
- `commission` and `recommission` take the same two flags for the vouch
  they run. A refused vouch there prints the picture and the `vouch`
  command to run next.
- Each run is journalled as `redundancy.vouch`, accepted or refused, with
  the digest and what you accepted.

**A copy whose loss was accepted never counts again.** When the catch-up
actually overrides a copy (one that didn't answer, or a later one that
doesn't count), the log starts a new history (`history 1` in `naut
redundancy status`). A copy at an older history counts for nothing. When
it comes back (the dead box repaired, say), it is told so on first
contact and the banner says "superseded". At its next start naut moves its
log aside, before replaying anything, to `oplog.jsonl.superseded-<time>`
(the newest one is kept), drops what its retain store keeps of the old
history (substitutes, acknowledgements, shelves), and syncs the
new history. It also stops running the old history's substitutes at once,
and its acknowledgements and shelves go (its alarms re-annunciate), even
while it leads: it then leads read-only for control and hands over to the
other controller once that one can take it. Under systemd (with
`Restart=on-failure`, as `naut deploy`'s unit has) it restarts itself
once, as soon as it is the
standby and the other controller leads synced at the new history
(journalled as `redundancy.oplog-superseded-restart`). Otherwise the banner
says why it waits, and you restart naut on it. If it has to take over
before that restart, it runs none of the old history's substitutes.

- Once a pair has a history above 0, a controller whose state was wiped or
  whose box was replaced also restarts once when it first joins. This is
  automatic under systemd.
- Right after such an override, if the leadership moves before the
  witness has synced (it normally syncs within half a lease), the new
  leader is alone again. Run `vouch --accept-loss` once more; it
  overrides nothing.
- The same half lease is the one window left: if the controller that
  accepted the loss dies before its first heartbeat reaches the witness,
  the other controller and the witness can go on at the old history, and
  what they commit then is superseded when it returns. Keep it running
  until `naut redundancy status` shows the witness synced.
- **A fork.** If people accepted losses on both controllers, each seeing
  the other controller silent and the witness not yet moved (the window
  above), both logs start the same history number with different
  contents. Neither counts the other,
  neither moves aside, and both say "operator log forked at history N
  (accepted by ...)". Choose one: run `naut redundancy vouch` on the
  controller whose log you keep and accept with `--accept-loss`. Its next
  catch-up as leader starts history N+1 (if the other controller leads,
  hand the lead over first), and the other side is superseded as above.
  A fork is the only case where the vouch acts on a synced copy that
  another copy counts beside.
- At a history above 0, a copy on an older naut build counts for nothing:
  upgrade all three members together. At history 0 nothing changes.

:::caution[The witness holds plant operator data]
The witness's state directory keeps a copy of the operator-intent log:
who started or stopped a substitute (and the tag and the value), who
acknowledged or shelved which alarm, and when. Guard the witness host
like a controller; its files are readable by the service user only.

Peer traffic, this log included, is encrypted by peer TLS (below),
unless it is turned off.
:::

#### The log stays small: compaction

The operator-intent log would otherwise grow forever. So the leader
compacts it: it drops the entries that no longer decide anything, such
as a substitute that ended, an acknowledgement that was cleared, a shelve
that was undone, or a browser session that signed out. Every other copy
then does the same.

- **What stays:** everything still in force, every operator note and
  every checkout run (a shift log is a record), and the last 7 days whole.
  So the log still grows by its notes and checkout runs, and nothing else.
- **When:** at most once a day. It starts once 20,000 entries (or 8 MB)
  are older than 7 days, and only while all three members answer, are
  synced and run a release that compacts, with their clocks within 5
  minutes of each other. Each controller rewrites its log file once at
  least twice the log's size is free on its disk.
- **The first compaction waits 7 days.** The 7 days count from the first
  time all three members run a release that compacts. Until then a
  downgrade works as before. A revert and a later re-upgrade do not
  restart them.
- **Seeing it:** once a copy's log is compacted, `naut redundancy status`
  says so on its log line: `operator-intent log: synced; compacted through
  seq 40210 (a build from before log compaction can't open it)`.
  `GET /api/cluster` gives the same seq as `log.compactedThrough`.

What it raises, and the fix for each:

- `oplog-compaction-blocked`: a compaction has waited more than 7 days,
  and the log keeps growing. The condition says why, and each reason names
  its fix:
  - a member that doesn't answer: bring it back;
  - a member still on an older release: upgrade it;
  - the clocks disagree by more than 5 minutes: correct the clock that is
    wrong (NTP);
  - a member runs newer keep rules than this controller: upgrade this
    controller.

  Any other reason (a copy not synced, superseded, diverged or lost, a
  vouch not spent yet) has its own condition, above.

  It is raised only once there is enough to compact. After an upgrade
  that leaves a member behind, that is 14 days at the earliest: 7 days
  after the first upgraded leader, then 7 days waiting.
- `oplog-compaction-disk`: a controller has too little free disk to
  rewrite its log file. It names the free space and what it needs (twice the log's
  size). Free some space; the rewrite runs again on its own.
- `oplog-peer-behind-base`: a member missed the part that was compacted.
  - "runs a build from before log compaction ... update it": the member is
    on an older release and can't be sent it. Upgrade that member.
  - "refuses its install": the member is on this release but its log
    can't take the compacted part (it holds entries the compaction does
    not fit). This happens when an old copy of the log file was put back
    on that member (a restored backup or disk image). Report it with the
    condition's text. Until it is fixed the pair has no spare copy of the
    log: operator writes need both other copies answering, and if the
    member is the other controller, there is no synced standby.
- `oplog-diverged`: a copy's log doesn't fit a compaction the other copies
  committed. It counts for nothing until naut restarts on it, which moves
  the log aside and syncs it again. Under systemd it restarts itself once,
  as soon as it is the standby and the other controller leads synced.
  Otherwise the condition says why it waits; restart naut on it.
- `oplog-compaction-refused`: the leader's check of what to keep did not
  check out, so nothing was dropped. That is a bug in naut: report it with
  the condition's text.

:::caution[No downgrade past compaction]
A controller on a release from before log compaction can't open a
compacted log, and refuses to start. Its error shows the start of the log
file's first line:

```
naut run: redundancy: operator-intent log: oplog: /var/lib/naut/oplog.jsonl: unrecognised line "{\"b\":{\"why\":\"compacted log: update naut, or export notes and start a new log\",\"t…"
```

A witness on such a release keeps running but answers 503 for that pair's
log, so the pair can't commit operator writes while the witness is one of
the two copies it needs.

- **The fix is to put the compacting release back.** Nothing is lost.
- **Before the first compaction** (no "compacted through" in `naut
  redundancy status` on any member), going back works as before.
- **Going further back after a compaction is not supported,** and there is
  no back-out tool. It means a new operator-intent log on all three
  members, so the pair loses its acknowledgements, shelves, substitutes
  and sessions, and its notes and checkout runs, which only the log holds.
  Export the notes first: `naut notes export` reads the log on either
  release, even with the controller stopped. The checkout runs have no
  export: keep the compacting release until they are no longer needed.
- **A build with compaction switched off again** (a later release that
  reverts it) still opens and runs a compacted log. It can't refill a
  member that lost its log, though, until a compacting release is back.
:::

#### Peer TLS

Every call on a peer port (votes, the handshake, the operator-intent
log's copies, the state stream) runs **TLS 1.3 by default**, with
nothing to configure. The token itself never crosses the network in the
clear.

**Each box has a key of its own.** At its first start a controller (and
the witness) makes a key in its state directory (`peer-key.json`, mode
0600), and a certificate for it that names the member (`a`, `b`, or
for the witness `witness@<incarnation>`, the pair's incarnation at that
witness) and is signed with a key derived from the peer token. The
key never leaves the box and is not in the env files. A box answering
for a member must show a certificate signed with the token's key that
names that member, and once the member's key is **pinned** at the
others, it must be that key: the token alone is no longer enough to act
as a member. There is no certificate authority, host name or date check,
so peers can be addressed by name or by IP (and the witness through a
floating address), and a controller whose clock is off still connects.

- **Pinned at first contact.** The first time two members talk, each
  pins the other's key (`peer-pins.json` in a controller's state
  directory; the witness keeps one pins file per pair). Every pin is
  journalled on the controllers (`redundancy.peer-pin`, with the
  member's name, the key's fingerprint, its address and the time) and
  logged; the witness logs them. Nothing re-pins by itself afterwards.
- **Check the fingerprints.** `naut redundancy status` (and `GET
  /api/cluster`) shows this box's own key and the ones it pinned for
  the others: `peer keys: this box SHA256:...; pinned: b SHA256:...,
  witness@8817281607883511391 SHA256:...`. Each box's own fingerprint
  must be what the others pinned for it. The witness prints its own at
  start.
- **Whoever answers first is pinned.** After a new pair's first start,
  a box replacement or an unpin, the first box that answers for a
  member with the token is pinned. So **do commissioning, upgrades and
  replacements on a trusted network, and check the fingerprints
  afterwards.**
- **A changed key is refused, loudly.** A box answering for a member
  with another key than the pinned one is refused: the controller that
  calls names it on `GET /api/cluster` and the banner, the member that
  refused it raises a condition (`refused a's peer TLS key`, with the
  address it came from) and journals both fingerprints. The message
  names the fix.
- **A replaced box, a lost state directory, or a new NIC.** The key is
  bound to its box: it is used while the machine-id is the same and at
  least one of the physical NICs it was made with is still there.
  Installing docker, adding a bridge (even moving the NIC into it), a
  VLAN, a VPN or a USB NIC keeps it; a disk cloned onto other hardware,
  a cloned VM with a new MAC, or a box whose only NIC was replaced makes
  a new key, and so does a lost or wiped state directory. The other
  members then refuse it. A controller whose state directory was lost
  therefore no longer rejoins by itself; a key file that can't be read
  (wrong owner or mode) is never replaced (the box waits until it can
  read it, so fix the file rather than delete it). The witness, like the
  controllers, needs a machine-id.
- **Replacing a controller, or one that lost its state directory:
  unpin it on the survivor.** Before starting the replacement, run on
  the **surviving** controller:

  ```sh
  naut redundancy unpin b
  ```

  It drops b's old key here and at the witness, journalled under your
  name. The old key **stays refused** (in the pins files, across
  restarts), so the old box, or a copy of its disk, never comes back as
  b. Then start the replacement: its new key is pinned at its first
  contact; check its fingerprint with `naut redundancy status` on that
  box. If the witness was not reachable, the command says so: run it
  again once it is (a retry only drops the pin at the witness, and never
  lifts the refusal). The witness drops a pin only on the survivor's
  word about that same old key, so an unpin never removes a key the
  witness pinned since. A rerun after an incomplete one only finishes
  the witness's part: it never touches a replacement already pinned
  here, and never lifts the refusal.
- **Unpinned by mistake (the same box)?** Run `naut redundancy unpin b`
  a second time: once both the survivor and the witness answer that the
  pin is already dropped, the refusal of the old key is lifted. The
  next box to contact with the token is pinned: do this only with the
  real box ready to connect.
- **Both controllers lost their state directories, or the survivor is
  down.** No controller holds a pin to drop, but the witness still
  refuses the new keys. Unpin on the witness box itself, with the
  witness stopped:

  ```sh
  # with the witness stopped (its service, or the process)
  naut witness unpin --state <its state directory> --cluster <cluster ID> a
  naut witness unpin --state <its state directory> --cluster <cluster ID> b
  # then start the witness again
  ```

  Stopping the witness takes the third vote from **every** pair it
  serves: do it while both controllers of each of those pairs are up
  and healthy, and start the witness again straight after. The cluster
  ID is `NAUTILUS_CLUSTER` in the pair's env files. The same command is
  the way out when the witness refuses an unpin because the survivor's
  own key is newer than the one it drops (both controllers were
  replaced in turn): it takes an unpin only from a controller pinned no
  earlier than the one it drops, so a token holder who answered first
  for a replacement can't unpin the survivor. A survivor that comes
  back afterwards still holds the old pin: run `naut redundancy unpin`
  there too (the witness keeps the key it pinned since).
- **A rebuilt witness needs nothing.** `naut witness --rebuild` (or a
  lost state file beside a kept `peer-key.json`) keeps the witness's
  key: its new incarnation (`witness@<incarnation>`) is taken by itself,
  its replies count only once both controllers adopt it, and the
  adoption drops the old incarnation's pin. A controller's calls other
  than votes (the log's copy, the operator commands' checks) go only to
  the incarnation the pair adopted.
- **The witness box replaced** (or its whole state directory lost, key
  and all). Its new key is refused by both controllers, so a box at the
  witness's address that holds the token is never taken as the witness
  by itself:
  1. `naut redundancy status` on each controller shows `new witness key
     waiting: SHA256:...`. Compare it with the key the new witness
     prints at its start (`naut witness — peer port ..., TLS, key
     SHA256:...`).
  2. If they match, run `naut redundancy unpin witness` on **both**
     controllers. Each then takes that very key, once; another key
     stays refused. An allowance not used by the pair's next adoption
     ends with it.
  3. The pair adopts the new witness as it would a rebuilt one.

  A controller whose pins file was reset (see below) has forgotten the
  witness's key: it takes the counted incarnation's name at first
  contact, the same trusted-network window as any first pin.
- **An unreadable pins file** is moved aside, never silently ignored
  and never an outage: every member is pinned again at its next contact,
  which is the moment the trusted-network rule above is for, and a
  condition (`peer-pins-reset`) stands for a day, past the re-pinning,
  to remind you to check the fingerprints. That includes the witness's
  key: a controller that lost its pins file learns it again from the
  witness incarnation it counts, at its first contact.

- **A token under 32 characters is refused at start**, by `naut run`
  and `naut witness`: the key's public half is visible to anyone who
  reaches a peer port, and a short token could be guessed from it
  offline. Draw a new one with `naut redundancy new-pair` and give it to
  all three. `naut check` warns about a short `NAUTILUS_PEER_TOKEN` in
  its environment before you upgrade.
- **A mismatch is named on the controller that calls.** A controller
  that reaches a peer speaking the other protocol (peer TLS off on one
  side, a release from before peer TLS, or something else answering at
  that address), or holding another key (another token, a key other
  than the pinned one, or something else answering), says so in `GET /api/cluster` and on the banner,
  naming the peer, until a call gets through again. The side that is
  called sees only a failed handshake in its log, and the witness has no
  `/api/cluster`: look at the controllers (a refused key is also a
  condition on the controller that refused it, and in the witness's
  log). The pair runs on any two
  members that agree. **Never turn peer TLS off to clear a mismatch**
  or a refused key:
  turn it on where it is off, or upgrade the old release; off would send
  the token to whatever answers.
- **Turning it off is for a lab bench only.** `redundancy: peer-tls:
  off` in the manifest, and `naut witness --peer-tls=off`, run the peer
  ports as plain HTTP: votes, the log and the token can then be read and
  replayed by anyone on the path. Each member says so at every start, in
  `GET /api/cluster` and on the banner, and `naut check` warns. Off, run
  the peer ports only over a **trusted link**: a dedicated network or
  VLAN, or a VPN such as WireGuard or a tailnet.

**Upgrading a running pair to peer TLS stops control briefly.** A box
with peer TLS and one without can't vote with each other, so while the
second box restarts no two members agree. Plan a maintenance window and
go in this order:

1. **The witness.** The controllers keep the lead between them.
2. **The standby.** When it stops, the leader holds only its own vote
   and fences itself. Control stops until the standby is back, has
   waited out its restart lease, and has won the election with the
   witness: about 5 to 10 seconds at a 2 s lease (less at the default
   1 s), plus the
   standby's own start time. The takeover is cold, as after any restart.
3. **The former leader.** It rejoins as the standby.

Turning peer TLS on or off on a running pair costs the same stop, in the
same order.

**Upgrading across a change of the vote protocol stops control once.**
Two members on releases with different vote protocols can't vote with
each other, and each says so (`redundancy.version-mismatch`). Upgrade
in this order:

1. **The standby.** The leader keeps leading on the witness's vote.
2. **The witness.** The leader loses its majority and stops. The
   upgraded standby takes over once the witness is back and has waited
   out its restart lease. Control stops for the witness's start time
   plus up to about a lease. The takeover is cold.
3. **The former leader.** It rejoins as the standby, with no stop.

Going back to the earlier release has the same stop, in the same order.
A member whose voter has granted an election on the new release keeps a
newer state file, which the earlier release refuses to start over: it
says so and names the release that wrote it. To go back anyway on a
controller, move its `quorum.state` aside: it re-adopts from the other
controller within seconds, as after a lost file. On the witness, rebuild
it (`naut witness --rebuild`, below) with both controllers up.

Any other order stops control for longer, because it waits for a
controller to start instead of the witness. Upgrading the leader first
stops control twice. **Keep the time between the first two steps
short.** In it, the leader rests on the witness alone: if the leader
fails, control stops until the witness is upgraded too. A release that
doesn't change the vote protocol needs no order: upgrade the standby
and the witness, then the leader, and only the leader's restart costs
a takeover.

**Rebuilding the witness loses nothing while both controllers are up**:
`naut witness --rebuild`, or a fresh state directory, is a new
incarnation that both controllers adopt after a quiet period, and the
leader then copies the log to it again. Adopt or rebuild a witness while
the controllers' storage writes quickly: the adoption needs a write at
both, and on slow storage (a state write slower than about a quarter of
the lease, as on some SD cards) expect one failover during it. **Never restore the witness's
state directory from a backup**: an older copy of the log under the same
incarnation can't be told from a current one, and could cost an
acknowledgement. Rebuild it instead. **Upgrade the witness first**: a
controller sees a witness from before this release as an unreachable
copy, which is safe, but leaves the log on the two controllers until the
witness is upgraded.

**Sign-ins go through the log too** (see browser sign-ins across a
takeover above): an operator stays signed in across a takeover on one
address. Elevation is not carried.

Alarm acknowledgements and shelves go through the same log. When the
other controller takes over and catches the log up (from the old leader,
the witness, or both), an alarm acknowledged
before the takeover stays acknowledged, and a shelf stays until its own
end. An acknowledgement is of an occurrence: once an acknowledged alarm
leaves that occurrence (it returns to normal, a latched alarm returns
unacknowledged, its tag goes dark, or it activates anew), the leader
clears the acknowledgement in the log, so a new occurrence annunciates
after a takeover. **The window:** if the leader dies after that and
before the clear is committed, the next leader can still carry the old
acknowledgement to the new occurrence. With two copies of the log
answering that is a few tens of milliseconds; while only the leader's
answers, the clear waits for another, so the window lasts as long as
that outage plus about 2 s.
Each acknowledgement names the occurrence it was for, and is applied
only to that one: an acknowledgement committed after its occurrence
ended acknowledges nothing (the journal notes it), and one made just
before a controller died and committed more than 60 s later is dropped.

**Equipment out of service** ([suppression by state](/guides/alarms/#suppression-by-state))
goes through the log too, and a synced takeover keeps it until its own
end. One made just before a controller died and committed more than 60 s
later is dropped; a return to service never is. A takeover that could
not catch the log up does **not** carry it: a window the log cannot vouch
for would hide alarms. The alarm journal says "out of service not
carried", the alarms show, and the new leader ends the window in the log
(no later takeover carries it back, even before that commits, unless
that controller restarts first: its log then brings the window back,
as it would on the other controller). The leader
also ends in the log a window that expired on its clock, so a controller
whose clock is behind finds none to restore; one that takes over while a
window runs restores no more than was granted. Take the equipment out again
if the work goes on.

**Escalation goes on at its level.** For the alarms an escalation policy
covers, the leader records each occurrence (its activation, and when it
began waiting on a person) in the log at every log tick, and its end. A
new leader continues an occurrence the field still asserts: it keeps its
ID (so the links already sent still name it), its activation time and
its escalation clock, and resends the current level once (`resend after
takeover`). One that began within a tick of the leader's death is not in
the log yet: the new leader starts it afresh at level 1. While a new leader's takeover is still
waiting (for its inputs to come live, or for the log to catch up), an
acknowledgement or a shelve sent to it is refused with "this controller
is taking over: its alarm state is not restored yet" (503); retry it a
moment later.

**When the takeover could not catch the log up** (the new leader's own
copy is unsynced and only one other copy answers, or neither does), no
acknowledgement is carried at all: acknowledged alarms annunciate again
on the new leader (the safe direction), and the alarm journal says
"acks not carried: takeover unsynced" when it held any. Shelves still
carry. Once its log syncs, an acknowledgement the log committed still
applies to an alarm that has stood since the takeover (its condition
read true at every scan): the alarm takes the acknowledged occurrence. An
alarm whose condition dropped in between is a new occurrence, and the
journal says the old acknowledgement was not carried. Binding an
acknowledgement to its occurrence needs all three copies of the log on a
build that has it (both controllers and the witness): an older copy
stores entries without their occurrences, and an acknowledgement that
passed through it applies to whatever occurrence is on, as before. Substitutes it held stay, marked "catch-up failed" until the log
confirms them.

**One set of credentials on both.** The pair is one controller to its
clients, so both need the same `NAUTILUS_TOKEN`, the same users file and
the same tag API certificate. They compare them at every handshake (a
few seconds apart) and say so in `GET /api/cluster` and on the
dashboard's banner when they differ; it never stops either from leading.
`naut deploy` leaves the state directory alone, so it does not copy the
users file: copy the same `users.json` to both controllers yourself (for
example with scp, into each one's state directory; each reloads it
within a second), and never add users separately on each box, since each
box salts its own password hashes and the same password still makes a
different file. A certificate renewal shows as a difference for the few
minutes it takes to reach both. "Could not be verified" means the two
controllers hold different `NAUTILUS_PEER_TOKEN`s (or something else
answers in the peer's place), not that the files differ. With peer TLS
on, different tokens show earlier, as a peer whose TLS key is not the
pair's.

The same goes for the **alarm contacts** when a channel pages people:
each controller keeps its own `alarm-contacts.json` and
`alarm-secrets.json` in its state directory, and a standby that has
other ones (or none) would page the wrong people, or nobody, after a
takeover. The controllers compare a digest of their content, keyed with
the peer token and never sent, at every handshake. When they differ,
`GET /api/cluster` and the banner say "alarm contacts differ from the
peer": copy both files from the controller that has the right ones into
the other's state directory (`scp -p`, keeping them mode 0600 and owned
by the service user), or set the same entries on both with
`naut alarms contacts set` and `naut alarms secrets set`. Like the other
credential checks, it never stops either from leading.

Both controllers must run the same `redundancy:` section (`peers:` and
`witness:`). If they don't (an edited manifest deployed to one box
only), both report it in `GET /api/cluster` and on the dashboard's
banner, and the one that isn't leading won't take over until they match
again; a leader keeps leading. **That can stop control after a second
fault**: if the leader's lease lapses while the other controller still
runs a different section, neither leads until the sections match. A live I/O apply is refused while the other
controller runs an older build that can't keep it: finish the upgrade on
both, then apply.

Each controller's tag API must be reachable by the other (a standby
forwards writes to the leader). The manifest's default address is
`localhost:8080`, so set `server.addr` (for example `:8080`) or
`NAUTILUS_ADDR` in `/etc/nautilus/env`; a pair member bound to localhost
only is refused at start.

## RBAC

The service account needs exactly this — no CRDs, no operator:

```yaml
rules:
  - apiGroups: [""]
    resources: [configmaps]
    verbs: [get, create, update]
  - apiGroups: [coordination.k8s.io]
    resources: [leases]
    verbs: [get, create, update]
```

(No `delete`: a releasing leader expires its own lease by writing an
epoch renew time, which is why the takeover is immediate.)

## From Go

The same seams are the library API — bring your own implementations or
use the provided ones:

```go
rt, _ := runtime.New(runtime.Options{
    // ...
    Retain:      retain.New("line1-retain", "retain.json"),
    Coordinator: elector, // anything with IsLeader() bool; leader.New(...) provides it
})
```

`runtime.Coordinator` is one method — `IsLeader() bool` — so a different
election scheme (a hardware keyswitch, a modbus arbiter) plugs in with a
few lines.

`elector.SetHealth(rt.Liveness)` makes the lease need live scans, as
`naut run` does; call it before `elector.Run`. `rt.Liveness(now, max)` is
nil while the runtime's scans are completing and starting on schedule,
else an error naming the stuck or starved task, so another election
scheme can ask it too. The same verdict drives the systemd watchdog
heartbeat and, standalone, the local gate.

`rt.Run(ctx)` returns after the last scan and, with a retain store, the
last save. Wait for it to return before the process exits, or the writes
since the saver's last tick are lost.
