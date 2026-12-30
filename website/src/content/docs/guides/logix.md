---
title: Allen-Bradley Logix
description: Read L5X exports as ladder and IEC types with no Rockwell software at all, and — with an agent beside a licensed Studio 5000 — convert projects, compile logic in CI, detect drift, and push a warm rung edit to a running controller.
---

Your Logix code lives in git as text. Every change is diffed and reviewed.
CI verifies it. The controller is checked for drift against the repo. You
watch live values and write setpoints from your editor.

**Nothing about the runtime changes.** Logix stays the controller and the
program of record; nautilus supplies the software engineering around it.
(The other direction, writing the logic in nautilus and generating the
Logix project from it, is [Authoring for Logix](/guides/logix-authoring-start/),
which is experimental.)

## From an `.ACD` to live rungs, in three steps

The whole path, start to finish. Each step names the release it needs;
[install the latest `naut`](/getting-started/#1-install-the-cli) and every
step works.

### 1. Convert the project to text: `naut logix convert`

**Needs:** `naut` v0.11.0 or later, and a [`logixd`
agent](#half-two-driving-a-project--the-logixd-agent) on a Windows machine
with a licensed Studio 5000 and the Logix Designer SDK.

An `.ACD` is a binary database only Logix Designer can open. `logixd` asks
the SDK to save it as L5X: the file goes up, the L5X comes back, and
`naut` runs on any OS.

```bash
export NAUTILUS_LOGIXD_URL=http://plc-box:8188    # where logixd listens
export NAUTILUS_LOGIXD_TOKEN=...                  # %ProgramData%\logixd\logixd.token on that machine

naut logix convert DemoLine.ACD DemoLine.L5X

# A whole folder of projects:
for f in projects/*.ACD; do naut logix convert "$f" "${f%.*}.L5X"; done
```

naut reaches logixd directly: it ignores `HTTP_PROXY` / `HTTPS_PROXY` and
refuses a redirect (new in v0.24), so a request goes only to the logixd its
URL names.

`--agent` and `--token-file` (new in v0.24; v0.23 has only `--token` and `NAUTILUS_LOGIXD_TOKEN`; a copy of the agent's `logixd.token`) set the same
two things per command. `--token <value>` works too, but a command line shows
in any process list, so naut warns when it is used. With neither,
`naut` tries `http://127.0.0.1:8188`, so if `logixd` stays on loopback
(the installer's default) reach it through an SSH tunnel instead of opening
a port:

```bash
ssh -N -L 8188:127.0.0.1:8188 you@plc-box &       # Windows OpenSSH Server
naut logix convert DemoLine.ACD DemoLine.L5X      # token still required
```

`logixd` installs with one command on that machine; see [Install
it](#install-it).

### 2. Import it as a nautilus project: `naut logix import --project`

**Needs:** `naut` v0.16.0 or later. No Rockwell software.

```bash
naut logix import --project demoline DemoLine.L5X
```

```
wrote demoline/MainProgram.ld
wrote demoline/nautilus.yaml
wrote demoline/tags/logix.yaml
1 ladder routine, 1 complete; 2 rungs, 2 carried
target.logix in nautilus.yaml: comm-path is needed to deploy (...); host is for naut logix serve and online edits (...); agent is optional: ...
```

The last line says which `target.logix` keys the import left out and what
each is for: the `comm-path` is needed to deploy, the `host` is for `naut
logix serve` and online edits, and the `agent` (the `logixd` URL) is optional,
since `naut` also reads `NAUTILUS_LOGIXD_URL`.

Every ladder routine becomes a nautilus PROGRAM in ladder source, with its
rung comments, its tags' descriptions and their initial values
(`HiLevelSP : REAL := 85.0`). The manifest gets `target: logix`, so
`naut check --target logix demoline` passes on what came across. A rung
with no nautilus form is never guessed at. When it can, the import keeps it
as its Logix text (`@logix verbatim`), which the writer sends back unchanged
and nautilus does not run; otherwise it becomes a comment, counted under *not
carried*. What the import covers, and what you do with
the project afterwards, is in [Authoring for Logix → Bringing an existing
program in](/guides/logix-authoring/#bringing-an-existing-program-in).

### 3. Watch it run: `naut logix serve` and the editor

**Needs:** `naut` v0.16.1 or later, and the VS Code extension 0.14.0 or
later (stable channel; on the pre-release channel, 0.13.1 or later). An
older extension draws the rungs but shows no values on program-scope tags.
An older `naut` (from v0.14.0) serves values, but the first write after
half a minute without one is refused with `EOF`.

```bash
naut logix serve --host 10.0.0.20 --l5x DemoLine.L5X
```

Set `nautilus.runtimeUrl` to `http://localhost:8080` and open
`DemoLine.L5X`. The rungs light up with the controller's values. Program
tags are served as `<Program>_<Tag>` (`MainProgram_StartPB`), and the
ladder view finds them from the rung's own `StartPB`. To write a setpoint,
click the pencil on a tag in the **Live Values** panel (or right-click it,
*Set Live Value…*); the write goes to the controller, but only when serve
runs with `--project` and the project allows writes (`target.logix.writes:
allowed`, from v0.24). Without them serve is read-only. [Live values from a running
controller](#live-values-from-a-running-controller) has the details.

No controller to hand? `naut logix emulate --l5x DemoLine.L5X` serves the
export's tags as a ControlLogix on `127.0.0.1:44818`; point `serve` at it
with `--host 127.0.0.1`. Like a controller, it refuses to read an Add-On
Instruction's local tags whose External Access is None, so what you see
through it is what you would see on the real one.

### A running controller and no file

You do not need an `.ACD` or an L5X to start. If you can reach the controller,
ask it for its own project, make that a nautilus project, and carry on from
there. Each step names what it needs; the [`logixd`
agent](#half-two-driving-a-project--the-logixd-agent) does the upload, so
you need it and a comm path (`naut logix browse` lists the ones it allows).

```bash
# 1. Upload what the controller is running, as L5X. Reads only; about 40 s.
naut logix upload --comm-path 'AB_ETH-1\10.0.0.5\Backplane\0' -o Plant.L5X

# 2. Make it a nautilus project. --comm-path and --host go into the manifest.
naut logix import --project plant \
  --comm-path 'AB_ETH-1\10.0.0.5\Backplane\0' --host 10.0.0.5 Plant.L5X

# 3. Check it.
naut check plant
naut logix diff --project plant Plant.L5X       # what it lists is what to look at before you change anything

# 4. Add `writes: allowed` under target.logix in plant/nautilus.yaml.
#    It lets nautilus change the running controller; --online is refused without it.

# 5. Change a rung in plant/, then see the plan and send it.
naut logix deploy plant                          # the plan: nothing is sent
naut logix deploy --online plant                 # the one routine you changed
```

The import ends by saying which `target.logix` keys it left out and what each
is for. The `comm-path` is needed to deploy (the flag above sets it). The `host`
is for `naut logix serve` and online edits, not for a download. The `agent` is
optional: `naut` finds `logixd` from `NAUTILUS_LOGIXD_URL`, then its default
URL, and a manifest `agent:` only pins one. The import never sets three other
keys, on purpose. `writes: allowed` lets nautilus change a running controller,
`downloads: allowed` lets it stop one, and `serial` pins which controller a
download may go to. Add each when you want it; [Writes to a running
controller](/guides/logix-authoring/#writes-to-a-running-controller) says what
each allows. The import prints a long list of notes about things Logix does at
an edge nobody has measured on a controller. It folds only notes that say the
same thing in the same words into one line with a count and the places; a note
that differs, or that says nautilus faults the scan, keeps its own line, and
`--verbose` prints every note on its own.

In VS Code, **nautilus: Compare Project with Logix Controller** runs the upload and
the `diff` for you (reads only) and lists the differences beside the editor and in
the Problems panel.

### Bringing the project up to the controller: `naut logix pull`

Steps 1 to 3 in one command, and the one to run again later:

```bash
naut logix pull --project plant --comm-path 'AB_ETH-1\10.0.0.5\Backplane\0' --json
```

It uploads (reads only), then brings the project up to what it found. Into a
directory with no `nautilus.yaml` it is `naut logix import --project` of a fresh
upload. Into an existing project it judges each generated file (routines, the
tag file, the types, Add-On Instructions, `definitions.L5X`) against
`logix-pulled.json`, which records what the controller held of each file the
last time the two agreed. `import`, `pull` and a deploy write it; commit it with
the project:

| Verdict | Meaning |
|---|---|
| `SAME` | The project has what the controller has. |
| `TAKEN` / `ADDED` | Only the controller changed it: the file is rewritten (and `logix-base.json` takes the routine, as `naut logix base --accept` does). |
| `KEPT` | Only you changed it: left alone. |
| `STOPPED` | You and the controller both changed it, or the file differs and no record says who changed it, or the controller's change could not be put into a file you wrote yourself (below). A file you deleted is `KEPT`, or `STOPPED` when the controller changed it too. |
| `GONE` | The controller no longer has a file the last import or pull made (a routine, the tag file, a type): delete it here, and its entry in `nautilus.yaml`, and pull again. It stays in `logix-pulled.json` until then. |
| `MANIFEST` | `nautilus.yaml` would need an edit: another controller name, a program, routine or task added or gone. |

**After a deploy.** A verified download or online edit, from the command line or
the editor, writes the record too, so a project written in nautilus from the
start can be pulled into. So does a deploy that finds nothing to send, when it
compared the project with an upload of its own. The next pull compares without
the tags' values, which move as the controller runs: a value changed in Studio
and nothing else is not a change to pull. An online edit records only
the routine it sent, and a refused or doubtful deploy records nothing. A
difference the deploy left in place (a routine somebody changed in Studio, a
preset tuned on the controller) is not recorded either, so the next pull still
shows it.

When Studio then changes a ladder routine you wrote by hand, the pull puts in only the
rungs that changed. Every other line of the file stays as it is. A changed rung
keeps its name, and its header if its comment is the same; its elements are laid
out as an import writes them.
Before anything is written, the merged project is compared with the upload, and
it must come out the same.

The pull stops and names the file when that cannot be done: the comparison still
differs, a comment that changed carries an `@allow` or `@logix` setting here, a
rung that changed has a comment inside it here, the logic writes a timer's
preset as it runs, or the file is not ladder. A tag file with comments or a
layout of your own stops too, and so does a tag added to the program in Studio
of a type nautilus cannot write (`LINT`, say). Put the change in by hand and pull again, or
take the controller's version of the whole file, which replaces your comments and rung names:

```bash
naut logix pull --project plant --take Fill.ld
```

For a tag nautilus cannot write, `--take` is enough: when the rungs are the same on
both sides your file stays as it is, and every later pull names the tag.

A timer's or counter's preset that no project file states (its `PT` is a tag,
say) is a warning when it changed since the last download, because no file can take it.

`STOPPED`, `GONE` and `MANIFEST` stop the whole pull: exit 5, **nothing is written**,
and the JSON names each one. `nautilus.yaml` is never rewritten, so `writes:`
and `downloads:` stay as you set them. To take the controller's change to a
file you also changed, put it in by hand and pull again, or accept a routine
with `naut logix base --accept`. A project imported before `logix-pulled.json`
existed has no record: import it again from a fresh upload, or deploy it. The report ends
with the `naut logix diff --json --ignore-values` of the project against the
upload. Files are staged beside their places and renamed together, then
`logix-base.json` and the record are written last; a failure in any of them is
an error, not a warning. `logix-base.json` holds routine fingerprints, block
settings and the names the controller had, not the text of tags, types or
Add-On Instructions, so a taken tag file or type is only the file. A fresh
pull into a directory that already holds a different file of the project's
names is refused (exit 2). Nothing here sends to a controller.

In VS Code, **nautilus: Read Controller into Project** runs this pull (reads the
controller only), shows the verdicts beside the editor and in the Problems panel, and never
passes a flag that overwrites a file you changed.

An online edit that is accepted in Studio 5000 and not assembled stops the pull: the upload
then has the old rung and the new one side by side, and neither is the program. The pull names
the routine and writes nothing. Assemble or cancel the edit, then pull.

#### Changed in Studio 5000

*New after v0.24: v0.24 and earlier releases do not notice this. Pull by hand.*

`naut logix serve --project` notices when the controller's logic is changed by anything but a
deploy of the project: a rung edited online in Studio 5000, or a download from another computer.
VS Code, with live values connected to it, then asks:

> The controller's logic changed outside this project (for example in Studio 5000). Pull it
> into the project?

**Pull** runs *Read Controller into Project*, by the rules above. **Not now** leaves it, and
that change is not asked about again; the next one is. A pull that stops or fails says why, and
is not offered again for the same change either: run the command once that is put right. Nothing is pulled without the click.
An edit made in steps (accept, test, assemble) is a change at each step.

Serve reads the controller's change counters every five seconds for this, one small read on a
connection of its own, and writes nothing. What it cannot tell is in
[the limits](/guides/logix-authoring/#what-it-does-not-do-yet).

#### Presets changed on the controller

*New after v0.24: v0.24 and earlier releases do not show this.*

A timer's or counter's preset set from an HMI, or typed in Studio 5000, is a tag value: the
change counters do not move for it, so the question above never comes. Serve compares the
presets the project's source states with the ones it polls anyway, every five seconds, and reads
nothing more from the controller for it. Operators tune presets in normal running, so VS Code
never pops up for this. A status-bar item shows it instead (**A preset differs**, or how many),
with each preset's value on the controller and in the project in its tooltip. A click asks:

> Presets on the controller differ from the project: update the project?

**Update the project** runs *Read Controller into Project*, by the rules above: the preset's
rung comes into the source, and nothing is sent to the controller. The pull's report names each
preset it takes. When the controller's logic changed too, the question says so, because the same
pull takes that as well, and the report lists those rungs besides the presets. **Not now** hides
the item for those values. Other values show it again, and so do the same values set again later:
once serve finds that the two sides agree (the preset set back, or a pull), the Not now is
forgotten. A reload of VS Code or a restart of serve keeps it.

A preset is shown only when the controller holds a value that `logix-base.json` does not record
for it (what the last deploy sent, or what an import or pull found). A preset you changed in the
source and have not deployed yet is not shown: the controller still holds the recorded value.
With no record of the preset (a project of one routine imported and since neither deployed nor
updated by a pull, or a transfer that ended in doubt), any difference is shown, and the pull
decides who changed it. A pull that takes the routine writes the record. Nothing is compared while a
deploy of the project runs, through serve or `naut logix deploy` in a terminal on the same
computer, and a download sends the project's presets, so it leaves nothing to show. An online edit that keeps a
preset tuned on the controller leaves it shown, since the two sides still differ.

Only a literal preset in a ladder rung (`d:TON(PT := T#5S)`) on a program or controller tag, an
array element included, is compared. Not compared: a preset in ST or one a `MOVE` writes (that is
logic, and an HMI's change does not last), an Add-On Instruction's own timers and timers inside a
structure or an Add-On Instruction's instance, an FBD block's stored setting, a preset no file
states (the pull names those), and a tag serve does not poll (`--tags`).

In VS Code, **nautilus: Plan Online Edit / Download** shows the plan alone, beside the
editor: it asks which, requests only the plan, and never confirms or sends.

The rest of the loop, the plan and its checks, and what an import carries, are
in [Authoring for Logix](/guides/logix-authoring/#the-loop).

---

The rest of this page is the reference behind those steps. There are two
halves, and the first needs nothing from Rockwell at all.

## Half one: reading L5X — no Rockwell software

An L5X is the XML Logix Designer writes on **File → Export**. `naut`
reads it directly, on any OS:

```bash
naut logix info    DemoLine.L5X     # what is in this export?
naut logix import  DemoLine.L5X     # UDTs -> IEC types, tags -> a tag file
naut logix graph   DemoLine.L5X     # RLL routines -> the ladder model
naut logix graph   DemoLine.L5X MainProgram/Flow  # one routine; an FBD one -> the FBD model
naut logix graph --list DemoLine.L5X  # tasks, programs, routines, AOIs and their instances
naut logix normalize DemoLine.L5X   # pin the attributes that move on every export
```

### Tags arrive documented

```bash
naut logix import DemoLine.L5X --scope '*'
# wrote logix_types.st (3 types) and tags/logix.yaml (8 tags)
```

```yaml
- { name: DwellTmr, role: input, type: TIMER, init: { PRE: 30000, ACC: 0 }, desc: "Dwell before the pump is allowed to restart" }
- { name: StartPB,  role: input, init: false, desc: "HS-101 start pushbutton" }
```

That `desc:` is the point. Logix keeps tag documentation in the **offline
project file**, so a live CIP browse cannot see it — `naut eip import`
has to leave descriptions empty. Reading the L5X recovers them.

UDTs come across as real IEC types. A Logix UDT has no BOOL members — an
authored BOOL is exported as a hidden byte host plus `BIT` overlays — so
nautilus declares the BOOLs you actually wrote. The import also notes each
one's bit (`@logix bit`), so a write gives the
[hidden hosts back](/guides/logix-authoring/#attributes-on-members-parameters-and-blocks-logix):

```
Analog_Input : STRUCT
  Raw : INT;
  EU : REAL;
  Alarms : Limits;
  History : ARRAY [0..9] OF REAL;
  (* @logix bit: ZZZZZZZZZZAnalog_In6.0 *)
  Fault : BOOL;
END_STRUCT;
```

### Letting an AI assistant work the chain

An assistant in your editor can read the controller and tell you what differs, and
it cannot send anything. `naut agents` gives a project with `target: logix:` three
tasks in `.vscode/tasks.json`: `naut logix pull --project . --json`, a diff of the
project against a fresh upload (`naut logix diff --project . --json`), and the
deploy plan (`naut logix deploy .`, no flag, which prints what would be sent and
sends nothing). The same three steps are the extension's commands
*Read Controller into Project*, *Compare Project with Logix Controller* and
*Plan Online Edit / Download*; called with `executeCommand` they return the report
the command shows, as plain data.

No task or command carries `--online`, `--download`, `--yes`, `--confirm` or a
plan token. Sending stays a person's step, after reading the plan. A
`tasks.json` you already have is never changed: `naut agents` says it kept it, and
the three tasks are yours to copy from naut's `templates/agents/logix-tasks.json`.
The diff task leaves the upload in `.naut-controller.L5X`, a whole controller, so
`naut agents` also adds `/.naut-controller.L5X` to the project's `.gitignore` if
it is not there.
The project's AGENTS.md names the same chain.

### The Logix view, in your editor

Open an `.L5X` and the **Logix** view in the nautilus side bar shows the
project the way Logix Designer's Controller Organizer does: tasks and the
programs they scan (main routine first), unscheduled programs, and Add-On
Instructions. Click a routine, or run **nautilus: Open Logix Routine…**,
and it opens in its own panel, in its own language:

| Routine | Shown as |
|---|---|
| Ladder (RLL) | rungs in the ladder view: contacts, branches, in-rung blocks, coils |
| Function block (FBD) | the FBD view, one network per sheet; connectors between sheets are drawn as `▷ Name` |
| Structured text (ST) | read-only text, highlighted as Logix Structured Text |
| SFC | listed, but not drawn yet; it offers to show the routine in the L5X |

Rendering only: nautilus draws what Logix exported and claims nothing
about how it executes, which is why an instruction it has never seen still
draws, as a box with its operands. The whole `.L5X` also opens in the
ladder view (every ladder routine, Add-On Instructions included) and diffs
**as diagrams** between git revisions. `naut logix graph --list` prints the
outline the tree is built from, and `naut logix graph <file.L5X> <routine>`
the routine itself.

**Live values follow Logix's scoping.** With `naut logix serve` running (next
section), every routine shows live values for its names as Logix resolves
them: a program's tag `Count` over a controller tag of the same name.

**An Add-On Instruction's logic reads one instance.** Its parameters and
locals hold whatever the instance running it holds, so the view reads one,
the way Logix Designer's instance context does. That is the only instance
there is, or the one **nautilus: Pick AOI Instance…** (the routine's title
bar) picks, for all of that AOI's open routines. With several instances and
none picked, the routine shows no values rather than another instance's.

**Read-only, and no live writes from it.** You don't edit a vendor export
here; edit it in Logix Designer, or through a project (below). The routine
views also offer no *Toggle Bit*, *Set Live Value* or *Force*: a name in a
Logix routine means its scoped tag, and a write by the bare name could reach
a different tag with the same name. Write from the Live Values panel, which
names tags as `naut logix serve` serves them.

### Drift detection

Every export stamps a new `ExportDate`, so a raw diff is never empty.
Normalizing pins that and the other volatile attributes, and then two
exports of unchanged code compare equal:

```bash
naut logix normalize --check controller.L5X repo.L5X
```

### Live values from a running controller

`naut logix serve` puts a running controller behind the same HTTP API a
nautilus controller serves, over EtherNet/IP, so the editor treats the PLC as
if it were one:

```bash
naut logix serve --host 10.0.0.20 --l5x repo.L5X
```

Then set `nautilus.runtimeUrl` to `http://localhost:8080`. Live values,
hover, the Live Values panel and *Set Live Value…* now work against the
PLC. Open that address in a browser for the gateway's status page: the
controller it reads, the poll rate, the age of the last poll and how long
its reads take. Those are the gateway's figures; the controller's own scan
time is in Logix Designer.

- **Tags are discovered, not configured.** The controller is browsed at
  startup and every user tag it can decode is served, except module I/O
  (`--tags` narrows it with globs such as `"Program:MainProgram.*"`).
  After a download or an online edit, from the editor or from Studio 5000,
  it is browsed again, so new tags show by themselves, with no restart
  (new after v0.24: an earlier serve needs a restart).
  Controller-scope tags keep their names. A program-scope tag is served as
  `<Program>_<Tag>`, because two programs may each have a `Sts`.
- **A name that is an IEC keyword** (`retain`, `of`, `to`) has a `_` after it
  in a project `naut logix import` writes, and
  [goes back without it](/guides/logix-authoring/#names-that-are-iec-keywords). Serve shows a tag under the
  controller's name (`retain`) and a structure's member under the project's
  (`Motor.retain_`). A set-value and `naut test --target logix` take either.
- **A struct tag's type is on `/api/meta`.** A UDT or Add-On Instruction
  instance is named by its controller type, so the editor's instance
  picker lists the controller's instances of a block (controller- and
  program-scoped) straight from serve, with no project file typing them.
- **A member the controller refuses to serve** (an Add-On Instruction
  local or UDT member with External Access None) can't be read, so its value
  shows as `—` with Bad quality, never as the zero the driver has to put in
  its place. An alarm on it is suppressed as *unreadable*, with the reason
  (see [alarms](/guides/alarms/)).
- **`--l5x` supplies descriptions.** A CIP browse can't read tag
  documentation, so hover and the tag table show the descriptions from an
  export of the running project.
- **A write goes to the controller, only where the project allows it.**
  From v0.24, a set-value needs `naut logix serve --project <dir>` whose
  `nautilus.yaml` says `target.logix.writes: allowed` and names this
  controller in `target.logix.host` (with `slot` and `port`). Otherwise it
  is refused with nothing sent, and the editor shows why; a serve without
  `--project` is read-only. Serve reads the setting again at each write,
  and with `audit.path` set it journals every set-value the setting
  refuses and every one sent; a write whose entry the journal cannot
  take is refused, nothing sent. A 500 means the write went through but
  its entry was not written; a retry sends the same value again and may
  leave one entry for the two sends
  ([Writes to a running
  controller](/guides/logix-authoring/#writes-to-a-running-controller)).
  What you see afterwards is the value
  the next poll read back, not the value you sent. A write names one value,
  so `P101.Run` works but a whole UDT doesn't. A tag the controller refuses
  to write returns its refusal.
- **Program commands say what to use instead.** A Logix controller holds no
  nautilus source and has nothing to warm-swap. *Diff with Controller* and
  *Download* explain that, and point at `naut logix drift` and
  `naut logix push`.

**Run it where the controller is reachable.** If only one machine can reach
the controller network, which is often the licensed Windows box, run
`naut logix serve` there and point the editor at that machine. `naut` is one
binary for Linux, macOS and Windows, and the path to the controller is still
direct EtherNet/IP.

**Why not route values through `logixd`?** The Logix Designer SDK reads and
writes one tag per call, at roughly half a second each by Rockwell's own
figure. It only does that with the project open and online, while the SDK
holds its licence session. EtherNet/IP reads many tags per request, every
250 ms, and keeps working when the licence doesn't. `logixd` stays the path
for project work: build, download, online edits.

This needs no Studio 5000, licence or Windows machine. It listens on
`localhost:8080`; writes are open to anything on this machine, just as with
`naut run`. A write here changes a running PLC, so a `--listen` beyond
loopback (`:8080`, a LAN address) is refused unless `NAUTILUS_TOKEN` is
set.

## Half two: driving a project — the `logixd` agent

Creating projects, compiling, downloading and online edits need the
**Studio 5000 Logix Designer SDK**, which is Windows-only, licensed, and
reachable only from a .NET client on the same machine — it is a gRPC
service bound to `127.0.0.1` with no remote protocol.

So nautilus does not talk to the SDK. It talks to **`logixd`**, a small
agent you run on the licensed Windows machine.

```
your laptop / CI  ──HTTPS+token──▶  logixd (Windows)  ──gRPC──▶  Studio 5000 SDK
     nautilus CLI                    tools/logixd                 127.0.0.1:53204
```

### What you need on the Windows machine

| | |
|---|---|
| Studio 5000 Logix Designer | **v31+**; **v37+** for `build`. Projects older than v31 are not supported. |
| Logix Designer SDK | 2.02.00 or later (installs `LdSdkService`). |
| .NET SDK | 10.x, to build `logixd`. The one-line install adds a private one if there is none. |
| FactoryTalk Linx | The SDK supports **only** FactoryTalk Linx — RSLinx is not supported. Your controller must be visible in the FT Linx Network Browser. |
| OS | 64-bit only. |

### Install it

In an **elevated** PowerShell on the licensed machine:

```powershell
irm https://github.com/joyautomation/nautilus/releases/latest/download/install-logixd.ps1 | iex
```

To pass options (any of `install.ps1`'s; `-Version 0.16.2` pins a release):

```powershell
& ([scriptblock]::Create((irm https://github.com/joyautomation/nautilus/releases/latest/download/install-logixd.ps1))) -Listen 0.0.0.0 -Port 8188
```

`logixd` is published as source, not as a binary. It links the SDK's .NET
client, which is Rockwell's and comes only with the SDK install, so it is
built on the machine that has it and nothing of Rockwell's is ever
redistributed. The script downloads `logixd.zip` from the release (v0.16.2
and later carry it), installs a private .NET 10 SDK under
`C:\Program Files\logixd-dotnet` if the machine has none (not on `PATH`,
used only by `logixd`), and runs `install.ps1` from the zip. From a clone,
run that directly:

```powershell
cd tools\logixd
.\install.ps1 -Listen 0.0.0.0 -Port 8188      # elevated PowerShell
```

That is the whole setup. It checks the prerequisites, builds `logixd`, mints
a bearer token, registers it to start at logon, adds a firewall rule, then
starts it and prints the licensing probe gate by gate — so you find out
whether the SDK is actually usable before you trust it, not later.

Re-running it is an upgrade; `-Uninstall` reverses it. The token lands in
`%ProgramData%\logixd\logixd.token`, readable by administrators only.

:::danger[Never set plain `DOTNET_ROOT`]
The installer **refuses to run** while `DOTNET_ROOT` is set, and prints the
two commands that fix it. Set **`DOTNET_ROOT_X64`** instead.

With plain `DOTNET_ROOT` pointed at an x64 install, `logixd` starts
normally, answers health checks, and then **every SDK call that needs a
FactoryTalk token fails with a bare `System.TimeoutException`** — no
message, no error code, nothing in any Windows or FactoryTalk log.

The SDK authenticates by launching `FtspAdapterLDSDK.exe`, which is a
**32-bit** process. A 32-bit app cannot resolve a runtime from an x64
`DOTNET_ROOT`, so it dies before it can answer and the client waits out a
five-second timeout. `DOTNET_ROOT_X64` steers only the x64 host.

This failure looks exactly like a licensing or FactoryTalk configuration
problem and is neither. It cost us a full day, which is why the installer
will not let you reproduce it.
:::

:::caution[Somebody has to be logged in]
The agent runs as an **interactive scheduled task at logon, not a service**,
because FactoryTalk authentication does not work from session 0. After a
reboot, logixd will not come back until someone logs in at the console.

That is a property of the SDK, not of the packaging. If you need it
unattended, the machine needs an auto-login.
:::

### When something isn't working

Start with `naut logix probe`. Every gate that fails now prints what to
do about it, underneath the failure. If the probe itself cannot connect, or
the symptom is in a verb rather than a gate, find it here.

| What you see | What it is | What to do |
|---|---|---|
| `logixd: unreachable ... connection refused` | The agent is not running. After a reboot this is almost always it. | Log in at the machine's console, then `Start-ScheduledTask -TaskName logixd`. The agent is an interactive task, not a service — see above. |
| `logixd: unauthorized: http://plc-box:8188 refused the token; check --token-file (or NAUTILUS_LOGIXD_TOKEN) against %ProgramData%\logixd\logixd.token on the agent's machine` | The agent answered HTTP 401: wrong bearer token. Re-installing mints a new one. With no token set at all the message reads `... wants a token and none was sent; set --token-file (or NAUTILUS_LOGIXD_TOKEN) from ...`. | Re-read `%ProgramData%\logixd\logixd.token` and pass it as `--token-file` or `NAUTILUS_LOGIXD_TOKEN`. |
| A bare `System.TimeoutException` from any SDK call, nothing in any log | `DOTNET_ROOT` is set to an x64 .NET. | Unset it, set `DOTNET_ROOT_X64` instead, restart the agent. The installer refuses to proceed while it is set. |
| `naut logix probe`: `The SDK is NOT usable: the licence is missing`, or `No valid license` from any verb | The Logix Designer licence on the agent's machine is missing or has expired. The SDK still lists processor types without one, and refuses every open, create and upload. | Activate it in FactoryTalk Activation Manager on that machine, then run the probe again. |
| `RxCMP_E_AUDIT_INVALIDOPTYPE - Invalid type.` on `build` or `download` | An instruction the project uses does not exist under that name. The L5X importer does **not** validate instruction names, so a bad one imports cleanly and only fails at verify. | Check the mnemonic. Neutral text uses the short spellings: `GE` `GT` `LE` `LT` `EQ` `NE` `MOVE` `LIMIT` — **not** the `GEQ`/`GRT`/`MOV`/`LIM` captions the ladder editor shows. Opening the project in Logix Designer and verifying names the rung and the fix; the SDK does not pass that detail through. |
| `RxCL_E_CANNOT_UPLOAD_PHYS_ADDR` going online | You passed a project file to an online edit. | Don't — an online edit takes no project file. See [Online edits](#online-edits). |
| `drift` reports a difference of megabytes on a project you just downloaded | A detailed export compared against a basic one. | Fixed in current builds: `drift` matches the repo file's export kind. If you see it, your CLI is older than your agent. |
| `build` fails on a project Logix Designer opens fine | Usually a real verify error the SDK reports only as a code. | Open the project in Logix Designer and run Verify Controller. Its error list names the rung and the instruction; that is currently the fastest way to a diagnosis. |

If a gate fails and the remedy does not resolve it, `naut logix probe
--json` gives the whole result, including which Logix revisions the agent
found installed.

### Check it before you trust it

```bash
naut logix probe --agent http://plc-box:8188 --token-file logixd.token
```

```
ok    sdk-service          LdSdkServer running
ok    logix-designer       installed: v38
ok    interactive-session  a user is logged on at the console
ok    live-sdk-call        v38 offers 106 processor types, e.g. 1756-L71
ok    create-project       created and closed a v38 1756-L71 project
```

The SDK needs several independent things — a FactoryTalk token, a FlexNet
feature, a CodeMeter entitlement — and each fails differently and
uninformatively, with whichever fails first masking the rest. `probe`
reports them separately so you know which one to fix.

### What you can then do

```bash
# Format conversion, either direction — two SDK calls, no GUI.
naut logix convert Plant.ACD Plant.L5X
naut logix convert Plant.L5X Plant.ACD

# CI for control logic: compile it. No controller, no downtime, no risk.
naut logix build Plant.ACD

# Does the controller still match the repo?
naut logix drift repo.L5X --comm-path 'AB_ETH-1\10.0.0.5\Backplane\0'

# What is really in the controller, as L5X. Reads only; ~40 s.
naut logix upload --comm-path 'AB_ETH-1\10.0.0.5\Backplane\0' -o Plant.L5X

# A warm rung edit on a RUNNING controller.
naut logix push Plant.ACD rungs.L5X \
  --program MainProgram --routine F07_Alarms \
  --at 12 --replace 1 \
  --comm-path 'AB_ETH-1\10.0.0.5\Backplane\0' --finalize
```

`naut logix serve --comm-path <path>` (or `--project`, which names it)
serves the same upload to the editor on `GET /api/logix/l5x`: the first
request starts it and answers `503` with `Retry-After` until it is done,
then the copy comes back with an `ETag`. `POST /api/logix/l5x/refresh`
uploads again, and so does every online edit or download from the editor.
A refresh that fails keeps the last copy and says why in `X-Upload-Error`.
With an [`auth:` block](/guides/auth/), starting an upload needs the `edit`
permission, by either route. A `GET` from someone who may only read gets the
copy the server holds; while no upload has been started it answers `409`,
saying who has to start one, and starts nothing.
It needs no nautilus project, so a controller you only want to look at
works too.

Don't transcribe the comm path out of a GUI. Ask:

```bash
naut logix browse
# AB_ETH-1\10.0.0.5              live        -  [allowlist; agent: reads + writes]
#     5069-L320ER/A, serial 2000002 answers at 10.0.0.5
# AB_ETH-1\10.0.0.5\Backplane\0  STALE       PlantCtl (1756-L85E)  [FT Linx; agent refuses this path]
#     FT Linx saved 1756-EN2T/D, serial 1000001 at 10.0.0.5; 5069-L320ER/A, serial 2000002 answers there now
```

`browse` lists two things: the paths in the agent's `LOGIXD_COMM_ALLOW`,
and the controllers FactoryTalk Linx has **saved** in its configuration,
with the controller name it saved. It does not scan the network. Each row
says what the agent allows through it: an agent with a list reads and
writes only through the paths on it and refuses every other path, reads
included; an agent with no list reads through any path and writes through
none.

FT Linx's configuration is a saved snapshot: swap a controller, or run a
different emulator at the same address, and the old row stays, old chassis
and old controller name included. So `browse` asks the address in each path
who is there, with one ListIdentity (the request FT Linx itself polls with,
sent by the agent, unicast), and marks the row:

| Status | Meaning |
|---|---|
| `live` | the device FT Linx saved at that address answers (same vendor, product and serial; vendor and product only where FT Linx saved no serial, and the row says so), or, for a path FT Linx never saved, something answers |
| `STALE` | a **different** device answers at that address now: the saved row (its chassis, slot and controller name) is out of date. Browse there again in the FT Linx Network Browser, or use the path the agent's allowlist names |
| `no-answer` | nothing answered at that address within 2 s |
| `not-probed` | the address isn't one the agent may ask (with an allowlist, only the addresses its paths name; without one, only the addresses FT Linx saved), the path has no IP address, or the agent predates the check (update `logixd`) |

A redundant ControlLogix pair shows `STALE` after a switchover, by design:
the address now answers from the other chassis's module, a different serial.

The check reaches the **first hop** only: for `AB_ETH-1\10.0.0.5\Backplane\0`
it proves what sits at 10.0.0.5, not the controller in slot 0, and it never
sees a project name. The controller names `browse` prints are always the
ones FT Linx saved. `--json` prints the same rows for tools.

If it finds nothing, browse to the controller once in the FT Linx Network
Browser, or name it in the agent's `LOGIXD_COMM_ALLOW`, and try again.

### Online edits

If you have a nautilus project of the controller (see [A running controller
and no file](#a-running-controller-and-no-file)), edit the project and run
`naut logix deploy --online` from it. It uploads the controller, plans what
changed, and sends the one routine you changed, with the checks and the plan
described in [Authoring for Logix](/guides/logix-authoring/#online-edit-of-one-routine).
You do not make an L5X by hand.

`push` is the lower level, for when you do have a hand-made L5X of rungs.
`--finalize` sends the change to the controller and, if it is in Run,
assembles it, in one step. It requires `--comm-path`: offline the SDK
**ignores** the option, so without it the edit would land as pending edits
nobody accepted while the command reported success. nautilus refuses
instead.

`push` sends the L5X as you give it: it does not check what the file
carries, tag data included. (`naut logix deploy --online` sends no tag
data and refuses a partial that carries any. On the controllers we
measured, Studio ignored a context tag's data on an online import, but
nothing checks that for `push`.)

`--accept` (send without assembling) is refused. Edits accepted but not
assembled lock the program: every later online edit fails until they are
assembled or cancelled, and the Logix Designer SDK can do neither, so only
Studio 5000 or a download (which stops the controller) gets the program
back.

An online edit takes **no project file**, but it does take a project
directory (`--project`) whose `nautilus.yaml` names the controller and
says `target.logix.writes: allowed`: an online edit changes what a
running controller does, so it goes only where a reviewed file allows it
([Writes to a running controller](/guides/logix-authoring/#writes-to-a-running-controller)).

```sh
naut logix push --comm-path 'AB_ETH-1\10.0.0.5\Backplane\0' --project ./line \
  --program MainProgram --routine MainRoutine --at 1 --replace 1 \
  --finalize rungs.L5X
```

It uploads the program the controller is running, imports into that, and
sends it back. This is not a convenience — it is the only thing that works.
A project file on disk **cannot go online** even when its logic matches the
controller byte for byte, because downloading stamps match information into
the project and that copy stays on the machine that did the download. Push
your repo's own `.ACD` and the SDK fails with:

```
RxCL_E_CANNOT_UPLOAD_PHYS_ADDR - Failed to upload physical address information.
```

which is about as far from "wrong project file" as an error message gets.
Pass `-o` if you want to keep the resulting project locally.

To check the controller still matches your repo, use `naut logix drift`
— it exits 1 on a mismatch, so it works as a CI gate. With `--logic` it
compares the logic: the routines, and each tag's type and dimensions, and
an alias tag's target (an alias moved to another I/O point is a
difference).

### Security

`logixd` can stop a controller. Treat it accordingly.

- Loopback by default. Binding a routable address **requires** a token, and
  the agent refuses to start without one.
- `LOGIXD_COMM_ALLOW` is agent-side configuration, never a request
  parameter: a pipeline cannot name a controller the operator has not
  blessed. It covers the controller a project was uploaded from too: a
  project opened on the agent cannot go online to, change the mode of,
  download to or online-edit a controller outside the list. An agent with
  no list refuses controller writes, on loopback too, until it is set
  (`install.ps1 -CommAllow`).
- Every path the agent touches is confined to `LOGIXD_WORKDIR`, compared
  after full resolution so traversal is rejected rather than string-matched.
- `download` never changes the controller mode unless explicitly asked.
- A write the agent has started (a mode change, a download, an online
  import) runs to its end even when the caller goes away: Ctrl-C on
  `naut logix deploy`, a `naut logix serve` that is killed. A cancel
  half-way would leave the controller in a state nobody chose, such as
  stopped in Program mode with the old program. Closing the session waits
  for the write too. The agent logs how the
  write ended; `naut logix drift` shows what the controller runs. An agent
  installed before this change cancels instead: reinstall it to get this.

None of that makes it safe to expose to a plant network. It is an agent for
a trusted host on a trusted link.

## What nautilus will not pretend to do

A **download stops the controller and resets tags to project values**, and
the SDK — unlike the GUI — neither changes the mode for you nor checks that
it is right. Gate it: a reviewed pipeline, an agent-side allowlist, and,
best of all, a permissive tag operators set from the HMI.

Byte-exact round-tripping of a hand-edited L5X is not offered, and nautilus
does not claim a generated rung and a hand-written one compute the same
thing. Where something cannot be done, the tooling says so rather than
imitating it.
