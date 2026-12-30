---
title: Siemens S7-1500 tags (Web API)
description: Read and write the tags of a Siemens S7-1500 CPU over its PLC Web API from a committed manifest, with scan classes, a measured scan-rate floor, per-tag quality and writes held while the CPU is not in RUN.
---

:::caution[Measured on one CPU]
Every timing on this page was measured on one S7-1500 1510SP, firmware 3.1.
They are that CPU's numbers, not a promise for yours. Other S7-1500 CPUs
have not been tried.
:::

A `driver: {type: siemens}` section lets a nautilus program running on your
computer or gateway read, and if you ask, write, the variables of an S7-1500
CPU over the CPU's **PLC Web API**. The CPU keeps running its own program.
nautilus is the other side of the wire: the PLC's tags become nautilus tags.

This is not the same thing as [the Siemens program
target](/guides/siemens/), where nautilus writes the program and downloads
it to the CPU (`naut siemens deploy`). Here the program runs in nautilus and
the CPU is a field device. A project does one or the other: `naut check`
refuses a `type: siemens` driver in a project with `target: siemens`, and the
error names both ways out.

```yaml
driver:
  type: siemens
  name: cpu1                         # names the companions; default siemens
  host: 192.0.2.10                   # the CPU's address; its web server must be on
  username: naut                     # a web server user on the CPU
  cert-sha256: 3f2a…                 # the CPU's certificate, pinned (64 hex digits)
  manifest: siemens_manifest.yaml    # from `naut siemens import`
  scan-rate: 500ms                   # the default scan class (driver default 1s)
  scan-classes: { slow: 10s }
  tag-classes: { slow: ["*_Totals"] }
tag-files: [tags/siemens.yaml]
```

`host:`, `username:`, `cert-sha256:` and `manifest:` are required. A project
that leaves one out fails `naut check`, not `naut run`. The driver never
dials while it is being built: it reads the manifest, checks every symbol
and type, and checks the scan rates against the
[floor](#scan-classes-and-the-scan-rate-floor), all offline. `naut check` and
`naut build` pass in CI with no CPU in sight. Several CPUs are several
entries in a `drivers:` list, each with its own `name:`.

## Set up the CPU

The driver talks to the CPU's web server over HTTPS. You need three things
on the CPU.

1. **The web server on** (HTTPS), so the Web API answers.
2. **A web server user** with these rights:
   - `read_value` to read tags.
   - `read_diagnostics` to read the operating mode. Without it `<name>__Run`
     stays FALSE and writes wait (see [Writes](#writes)). The status
     row names the missing right.
   - `write_value`, only if the manifest has writable tags.
3. **The certificate's SHA-256**, to pin. CPUs ship self-signed
   certificates, so the driver has no authority to ask. It trusts one
   certificate, by its hash, and refuses the connection if the CPU shows
   another.

```sh
naut siemens cert --host 192.0.2.10
```

That prints the hash of the certificate the CPU presents. It is only as safe
as your network at that moment: compare it with the certificate the CPU shows
(its web server page, or TIA Portal's certificate manager) before you put it
in `cert-sha256:`. The driver only speaks `https`, and it never follows a
redirect.

### The password

The password is never in `nautilus.yaml`. The driver looks in this order and
uses the first that applies:

1. `password-env: CPU1_PW` names the environment variable that holds it.
2. `password-file: /etc/nautilus/cpu1.pw` names a file that holds it. The
   path must be absolute, so the secret lives outside the project.
3. Neither key: the variable `NAUTILUS_SIEMENS_WEB_PASSWORD_<USERNAME>` (the
   user name in capitals, other characters as `_`), or the file named by
   `NAUTILUS_SIEMENS_WEB_PASSWORD_<USERNAME>_FILE`. This is the variable
   `naut siemens deploy` reads for the same web user.

Naming both `password-env:` and `password-file:` is an error. A password
that cannot be found is not: the project still loads, `naut check` warns,
the driver sends nothing to the CPU (a wrong login, repeated, can lock a web
server), its tags read `NotConnected`, and the [status row](#the-status-row)
says every place it looked.

If the CPU refuses the login, the driver does not try again for 10 minutes,
for the same reason, and says so on the status row.

## The manifest

`siemens_manifest.yaml` binds each nautilus tag to one CPU variable.

```yaml
tags:
  - { name: Level,    symbol: '"Tanks".Level',   type: REAL, area: DB }
  - { name: Count,    symbol: '"Tanks".Count',   type: DINT, area: DB, scanclass: slow }
  - { name: Valve,    symbol: '"Tanks".Valve',   type: BOOL, area: DB, writable: true }
  - { name: FirstScan, symbol: '"FirstScan"',    type: BOOL, area: M }
```

| key | meaning |
|---|---|
| `name` | the nautilus tag, as the program declares it under `VAR_EXTERNAL` |
| `symbol` | the CPU variable as the Web API names it: `"Tanks".Level`, `"Main_DB".dwell.ET`, `"Data".arr[3]` |
| `type` | `BOOL`, `SINT`, `INT`, `DINT`, `LINT`, `USINT`, `UINT`, `UDINT`, `ULINT`, `BYTE`, `WORD`, `DWORD`, `LWORD`, `REAL`, `LREAL` or `TIME` (read as milliseconds) |
| `area` | `DB` for a data block member; `I`, `Q` or `M` for a PLC tag-table tag. It prices the read in the [floor](#scan-classes-and-the-scan-rate-floor) |
| `scanclass` | the scan class that polls it; empty is the default class |
| `writable` | `true` makes the tag an output too (see [Writes](#writes)) |
| `desc` | the variable's comment, for the tag file |

The manifest is decoded strictly: a misspelled key is an error, not a
silently dropped binding. A name used twice (compared without regard to
case), a missing or unparseable `symbol:`, and a type the driver does not
read all fail `naut check`. `writable: true` on a `TIME` fails too, because
a TIME write is not supported yet. A `tag-classes:` entry in
`nautilus.yaml` overrides a manifest's `scanclass:`, so you can regenerate
the manifest and keep the polling policy in your project.

A binding without `area:` still loads, but it is priced as a tag-table tag,
the dearer kind. Give each data block member `area: DB`.

## Generating the manifest: `naut siemens import`

Point the importer at the CPU. It browses the Web API and writes the
manifest and a tag file. It only reads: nothing it does writes to the CPU.

```sh
naut siemens import --host 192.0.2.10 --user naut \
  --cert-sha256 3f2a… --root Tanks --root Pumps
```

Without flags it takes `--host`, `--user` and `--cert-sha256` from the
project's `type: siemens` driver (the one whose `host:` matches, or the only
one) and the password by the driver's own route, so in a project with the
driver already written this is just `naut siemens import --root Tanks`. If no
route yields a password it also reads `NAUTILUS_SIEMENS_PASSWORD`, or the
file named by `NAUTILUS_SIEMENS_PASSWORD_FILE`.

What it imports:

- **PLC tag-table tags**, always.
- **Data blocks you name** with `--root <name>` (repeatable), or all of them
  with `--all-dbs`. The CPU does not say which data blocks are an FB's
  instance data, so none is imported unless you name it. The summary lists
  every data block it saw with its number and member count, and the flag to
  import it. A block you name that refuses to browse fails the import. With
  `--all-dbs`, a block that refuses is skipped and listed.
- A structured variable the CPU lists with members (a DTL, an IEC timer) is
  imported member by member.
- Arrays, and types the driver does not read (`STRING`, `WSTRING`, `CHAR`),
  are listed as `skipped:` with the reason, and never reach the manifest.

Tag names are the variable's path joined with `_` (`"Tank"."Level"` becomes
`Tank_Level`; a tag-table tag keeps its name), reduced to an identifier.
Two variables that would share a name fail the import, naming both, and
nothing is written. `--tags` keeps only names matching comma-separated globs,
and `--prefix` goes in front of every name. Narrowing never renames a tag.

`import` writes `siemens_manifest.yaml` and `tags/siemens.yaml` (change the
second with `--tags-out`). Both are generated, carry a header saying so, and
are byte-identical on a re-run against an unchanged CPU. A failed import
writes neither file. A symlinked target keeps its link, and a `--tags-out`
that names the manifest is refused. When the import's scan settings would fail `naut check`,
it says so before you find out.

The tag file declares every tag as `role: input` and adds the two
[companions](#the-companions-__online-and-__run). `--name` sets the driver
name the companions are named after; otherwise the import takes the
project's `siemens` driver (`siemens` for a `driver:` section, the entry's
`name:` in a `drivers:` list).

```sh
naut siemens tags siemens_manifest.yaml -o tags/siemens.yaml
```

re-derives only the tag file from the committed manifest. It needs no CPU,
so it runs in review or in CI. `--skip` leaves out the tags (globs) you
declare by hand.

**Writable tags are yours to mark.** The import never writes `writable:
true`, and a re-import replaces the manifest, so a `writable: true` you added
is lost. Add it again after each import (a diff shows it), and see
[Writes](#writes) for what the tag then needs.

## The companions: `__Online` and `__Run`

The driver adds two BOOL inputs named after the driver: `cpu1__Online` and
`cpu1__Run` for `name: cpu1`, `siemens__Online` and `siemens__Run` for a
`driver:` section without a name. Characters an identifier cannot hold
become `_`. The import writes both into `tags/siemens.yaml`, so you do not
declare them.

- **`<name>__Online`** is TRUE while the CPU answers. One failed round, a
  request that gets no answer in time or an error, does not change it. Two in
  a row make it FALSE. The driver then probes the CPU one request at a time,
  backing off from 1 s up to 30 s, and `__Online` returns when one succeeds.
- **`<name>__Run`** is TRUE while the CPU reports RUN. In STOP it is FALSE
  and `__Online` stays TRUE: a stopped CPU still answers. It needs
  `read_diagnostics`. Without it `__Run` stays FALSE, the reads go on, and
  the status row names the right.

Use them as permissives in the program:

```iecst
Permissive := cpu1__Online AND cpu1__Run AND Tank_Ready;
```

A CPU that is down when nautilus starts does not fault the program. Its tags
read their `init:` (or the zero of their type) with quality `NotConnected`,
and both companions read FALSE.

## Per-tag quality

The driver reports quality for the tags that are not Good:

- **`Stale`**: the value is held, greyed, with its age. The CPU stopped
  answering, or a round for the tag's scan class failed or came back too late.
  One failed round marks that scan class Stale at once, before `__Online`
  goes FALSE.
- **`Bad`**: the CPU answered the round but refused this tag (an unknown
  symbol, or a value the type cannot hold). Only that tag; the rest of its
  class stays Good, and the status row counts the refused tags.
- **`NotConnected`**: the tag has never been read.

The companions are the driver's own truth and are always Good.

## Scan classes and the scan-rate floor

A scan class is a poll period and the tags polled at it, as with the other
manifest drivers. `scan-rate:` sets the default class (default `1s`),
`scan-classes:` adds named ones, and a tag joins a class by its manifest
`scanclass:` or by a `tag-classes:` glob. A tag two `tag-classes:` globs
match is an error.

All classes share one Web API session and one request at a time. A round is
one bulk request that carries the class's reads and the CPU's mode. A round
waits at most twice its period, and at least a second, for its answer.

The Web API is slow, so the driver **refuses a scan period it cannot meet**,
at `naut check`:

- a period under **100 ms**, which was not measured;
- a period shorter than **twice the measured round** for the class's tags;
- classes that together would keep the session busy more than **half** the
  time.

The round is estimated from numbers measured on one 1510SP, firmware 3.1:

| cost | measured |
|---|---|
| each bulk request (up to 200 calls) | about 2.5 ms |
| each data block member (`area: DB`) | about 0.3 ms (0.29 to 0.31) |
| each tag-table variable (`area: I`, `Q`, `M`, or none) | about 2 ms (1.96 measured) |

The mode read counts as one more data block member. So 200 data block
members take two bulk requests and about 67 ms, which needs a period of at
least 135 ms. 48 tag-table tags take about 99 ms and need 198 ms. **Tag-table
reads cost about six times a data block member's**, which is why `area:`
matters: put the values you poll fast in a data block.

The error names the minimum and the fixes: raise `scan-rate`, move tags to
a slower scan class, or read them over OPC UA.

The CPU closes a keep-alive connection after 100 requests, so about one
round in a hundred pays a new TLS handshake, around 160 ms on the bench.
That round is slow, not wrong: the floor leaves room for it, and the status
row's "longest round ms" shows it. A round that has to log in first gets five
more seconds before it counts as failed.

## Writes

A manifest tag with `writable: true` is an output as well as an input:
declare it with `role: output` in your project's tags. The tag is still
read, for the start-up baseline and the read-back. The import writes
every tag as an input, so for a writable tag leave it out of the generated
file (`--tags-skip`) and declare it yourself.

Writes go through the same write gate every driver uses, and the CPU takes
them only in RUN. The rules:

- **Gate closed, nothing is sent.** While the write gate is closed (the
  scans are not live) nothing is queued, and anything waiting is dropped.
  When the gate opens again, every output goes out with the program's
  current value.
- **Held outside RUN.** While the CPU is in STOP, its mode cannot be read
  (the web user lacks `read_diagnostics`), or it does not answer, commands
  wait and nothing is sent. Only the latest value of each tag waits. The
  status row says why, and the log says when a hold starts and ends. A
  write can still land up to one round after the CPU left RUN.
- **The first push is a baseline, not a command.** After start, once the CPU
  is in RUN and every scan class has been read, the driver compares each
  output with the value it read from the CPU. Equal, nothing is sent.
  Different, or unreadable, it writes once. A program never drives a start-up
  value the CPU already holds.
- **An unchanged value is not a command.** After the baseline, only a change
  goes out.
- **Reasserted when the CPU restarts.** When the CPU enters RUN, it started
  from its start values, so every output is sent again. When `__Online`
  comes back after an outage, the driver does the same, because the CPU may
  have restarted. `reassert-on-reconnect: false` turns off only that second
  case; entering RUN always re-sends.
- **A failed write goes again.** A write request that gets no answer, or an
  error for the whole request, is a failed round: its commands stay queued
  and go out on a fresh connection. A level written twice is the same level.
- **A refusal is not retried.** A write the CPU refuses is logged once,
  counted, named on the status row and not tried again until the value
  changes. A value the tag's type cannot hold (70000 in an `INT`) is never
  sent, and is logged and counted the same way.
- **Writes do not starve reads.** After a write request, a round that is due
  goes first. A write costs about 3 ms plus 0.3 ms per tag written in the
  same request, measured on the same CPU (50 tags in one request took about
  19 ms). The floor prices the reads only.

On the 1510SP, a STOP held the writes within about a second, the CPU kept
the last value written, and entering RUN again sent every output once.

**Known limits.** A STOP followed by RUN again between two mode reads, faster
than the fastest scan class's period, is not seen, so nothing is re-sent. A
write that timed out can still land after a newer value sent on the fresh
connection, leaving the older level until the next change. A write request
the Web API re-sends after its own re-login does not look at the write gate a
second time.

**Not supported yet.**

- `TIME` is read only. `writable: true` on a `TIME` fails `naut check`.
- The driver has an event command, a trigger that is never sent late or
  twice, but nothing in a project can mark a tag as one yet. Today every
  writable tag is a level.
- `redundancy:` with a siemens driver is refused: the driver has no send gate
  for a standby yet, so a standby would read the CPU as hard as the leader.

## The status row

`/api/drivers` and the editor's driver panel show one row for the CPU. Its
state follows what the driver sees:

| state | when |
|---|---|
| `connecting` | not yet answered |
| `connected` | `RUN · reading 3 tags in 2 scan classes`, plus `, writing 1` with outputs |
| `degraded` | the CPU is in STOP with commands queued (`writes held`); the mode is unreadable; some tags are refused (`1 of 3 tags refused by the CPU — check the symbols`); or a write was refused |
| `error` | no password, a login the CPU refused, or the CPU is not answering |

A CPU in STOP with nothing queued reads `connected`: that is the CPU's
state, not a fault of the driver's. The row carries counters: tags read,
round time and longest round, last login time, polls, poll errors, timeouts,
overruns, reconnects, and with outputs, writes, write errors, queued,
reasserts and the longest write.

## OPC UA instead

S7-1500 CPUs can also serve OPC UA, which needs a licence on the CPU. If you
have it, the [`opcua-client` driver](/guides/opcua-client/) reads the CPU
that way. The Web API driver is the route that needs no licence.

## Not supported

- **Other CPUs.** The driver is built for the S7-1500 and was measured on a
  1510SP. A CPU that serves the same Web API may work. It has not been
  tried.
- **S7comm (the older, PUT/GET protocol).** Not planned until a CPU without
  the Web API needs it.
- **Arrays, strings and `TIME` writes.** The import skips arrays and string
  types, and `TIME` is read only.
