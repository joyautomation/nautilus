---
title: Authoring for Logix (experimental)
description: The short path from a nautilus project to a running ControlLogix or CompactLogix controller — write, check, test, deploy and watch it live.
---

:::caution[Experimental]
The Logix target is a proof of concept, and **a download stops the
controller**. Read
[What it does not do yet](/guides/logix-authoring/#what-it-does-not-do-yet)
before pointing it at a controller that matters.
:::

With a Logix target, **nautilus is where the logic is written**, and the
controller runs what nautilus generated. Studio 5000 runs headless behind
`logixd` as compiler and loader. This page is the steps; the
[reference](/guides/logix-authoring/) has every rule, limit and refusal.
To keep Logix as the program of record instead, see the
[Allen-Bradley Logix guide](/guides/logix/).

## What you need

- `naut` on your machine, any OS.
- For deploying: a [`logixd` agent](/guides/logix/#install-it) on a Windows
  machine with a licensed Studio 5000 (v37 or later for builds), and a
  controller it can reach through FactoryTalk Linx.
- Nothing else for writing, checking and testing: those are pure Go.

## 1. Start a project

To bring in a program you already have, import a full L5X export:

```bash
naut logix import --project ./line Line.L5X
```

The import's notes say what it could not carry
([details](/guides/logix-authoring/#bringing-an-existing-program-in)).

To write one from scratch, add a `target: logix` section to the
`nautilus.yaml` of an ordinary nautilus project:

```yaml
name: demoline
tasks:
  - program: MainProgram.ld
    scan: 100ms
tags:
  - { name: StartPB, role: input, init: false, desc: "P-101 start pushbutton" }
  - { name: StopPB, role: input, init: false, desc: "P-101 stop pushbutton, NC" }
  - { name: LevelPct, role: input, init: 0.0, unit: "%", desc: "T-101 level" }
  - { name: HiLevelSP, role: setpoint, init: 85.0, unit: "%", desc: "LAH-101 setpoint" }
  - { name: RunCmd, role: output, init: false, desc: "P-101 run command" }
  - { name: HiLevelAlm, role: output, init: false, desc: "LAH-101 active" }
target:
  logix:
    controller: DemoLine
    processor: 1756-L85E
    revision: "38.11"
    comm-path: AB_ETH-1\10.0.0.5\Backplane\0   # how logixd reaches it
    host: 10.0.0.5                              # live values, tests
    side:
      heartbeat: Nautilus_Scan                  # exact scan counts in tests
```

with the program in `MainProgram.ld`:

```iecst
PROGRAM MainProgram
VAR_EXTERNAL
    StartPB, StopPB, RunCmd, HiLevelAlm : BOOL;
    LevelPct, HiLevelSP : REAL;
END_VAR
LD
  RUNG seal (* P-101 seal-in: Start latches the run command, Stop drops it *)
    [ StartPB | RunCmd ] /StopPB ( RunCmd )

  RUNG alarm (* LAH-101 when the level is at or above the setpoint *)
    GE(LevelPct, HiLevelSP) ( HiLevelAlm )
END_LD
END_PROGRAM
```

and a first scenario in `demoline_test.yaml`:

```yaml
tests:
  - name: start latches the run command, stop drops it
    steps:
      - given: { StartPB: true }
        scans: 1
        expect: { RunCmd: true }
      - given: { StartPB: false }
        scans: 1
        expect: { RunCmd: true }
      - given: { StopPB: true }
        scans: 1
        expect: { RunCmd: false }
```

`controller`, `processor` and `revision` name the controller you have;
[A project with a Logix target](/guides/logix-authoring/#a-project-with-a-logix-target)
says what the rest of the section does.

## 2. Check and test

```bash
naut check                    # the target's rules, plus everything else
naut test                     # scenarios on the nautilus runtime, virtual time
```

`naut check` names anything the controller can't express, before anything
is written
([what the target accepts](/guides/logix-authoring/#what-the-target-accepts)).

## 3. Deploy

Point `naut` at your `logixd` agent:

```bash
export NAUTILUS_LOGIXD_URL=http://plc-box:8188
export NAUTILUS_LOGIXD_TOKEN=...   # logixd.token on that machine
```

Then, for a project like the one above, build it on the agent (nothing
goes to the controller):

```bash
naut logix deploy             # write, import and build through logixd
```

A project whose Logix program has several routines (many imports do)
builds nothing here: it prints what an online edit would send
([Online edit of one routine](/guides/logix-authoring/#online-edit-of-one-routine)).

Anything that changes the controller has to be allowed in `nautilus.yaml`
first. Both settings are refused by default:

- **Online edit**, which keeps the controller running, needs
  [`target.logix.writes: allowed`](/guides/logix-authoring/#writes-to-a-running-controller):

  ```bash
  naut logix deploy --online
  ```

- **Download**, which stops the controller, is two commands: the first
  prints the plan and sends nothing; the second needs
  [`target.logix.downloads: allowed`](/guides/logix-authoring/#downloads-confirmed-by-flags)
  and the plan's token. A download confirmed this way also needs an
  [`audit.path`](/guides/logix-authoring/#its-audit-entry) in the manifest,
  a durable directory for its audit entry; without one it is refused.

  ```bash
  naut logix deploy --download
  naut logix deploy --download --yes --program-mode --confirm <controller> --plan <token>
  ```

  Read the [plan](/guides/logix-authoring/#the-downloads-plan-and-confirmation)
  and [what a download does with tag values](/guides/logix-authoring/#what-a-download-does-with-tag-values)
  before you run the second one. The controller **stays in Program mode**
  afterwards, its logic not running. To have a controller that was in Run
  put back after a verified download, add `--run-after` to both commands
  (the plan's token covers it).

## 4. Watch it, and edit from VS Code

```bash
naut logix serve --project .
```

Set `nautilus.runtimeUrl` to that server, and VS Code shows live values on
your source, and pushes online edits and downloads
([From the editor](/guides/logix-authoring/#from-the-editor)).
Writing a tag value from those live values needs
`target.logix.writes: allowed` too.

## 5. Test on the controller

```bash
naut test --target logix      # the same scenarios on the controller, real time
```

It writes the tests' inputs to the running controller, so it needs
`target.logix.writes: allowed`.
