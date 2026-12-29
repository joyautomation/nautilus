# Design brief: nautilus as the IDE for a Siemens S7-1500

Status: **design.** Issue #789, part of #725. Decisions D1–D6 are taken
(§8, 2026-11-17).

> Siemens target: an anti-corruption layer in both directions, the same
> place on the map as the Logix target. Its writer, agent and importer are
> the only places Siemens spellings appear: OB, FB, DB, SCL, `"quoted"`
> globals, `#` locals, SimaticML. Upstream is Languages and the Manifest.
> `siemens/facade` is an application layer for `naut siemens serve`, like
> `logix/facade`.

## 0. Goal and done-when

Nautilus is the IDE for a Siemens S7 PLC. Editing, compiling, downloading,
monitoring and forcing all happen from nautilus and its VS Code extension.
The Siemens CPU is the runtime in place of `naut`, and nobody opens TIA
Portal. Importing or viewing Siemens files is a side benefit. A step that
only gets as far as "we can read their files" does not count as done.

**Done when** someone with a fresh clone of a nautilus project:

1. edits ST or LD in VS Code,
2. runs one command (or clicks one button) that compiles and downloads it to
   an S7-1500,
3. watches live values and the ladder overlay, writes a value, changes a
   rung and downloads again,

and no TIA window is open at any point. This is proven on an ET 200SP CPU
1510SP-1 PN, FW V3.1, which is in the S7-1500 family.

The shape is copied from the Logix path ([logix-authoring.md](logix-authoring.md)):

| Logix | Siemens |
|---|---|
| `logix/writer` | `siemens/writer` |
| `logixd` | `tiad` |
| `naut logix serve` + the rung overlay | `naut siemens serve` + the same overlay |

One thing is easier than with Logix: TIA builds blocks from SCL text
sources, so the codegen direction is a documented import path, not a
reverse-engineered one *(verify in S2)*.

## 1. The loop

```
VS Code ── edit .st/.ld ──▶ naut check --target siemens   (one rule table with the writer)
                │
                ▼
     naut siemens deploy          (or the extension's Download button → POST /api/siemens/deploy, NDJSON)
       1. writer: project → SCL sources (.scl/.db/.udt) + tag table XML + station spec
       2. tiad: create/open project, apply station, import sources, compile
          (messages mapped back to nautilus lines)
       3. tiad: data layout check (§3.5) → "unchanged, keeps the data"
          or "may reset DB X"; the second needs an explicit yes (--reset-data)
       4. tiad: download, start; online compare (project == CPU)
                │
                ▼
     naut siemens serve           (Linux, pure Go; the normal /api/* runtime API)
       PLC Web API (JSON-RPC over HTTPS): values, writes, RUN/STOP, diagnostics
       monitor, ladder overlay, HMI, alarms, history and Sparkplug work unchanged
```

| nautilus feature | On a Siemens target |
|---|---|
| ST, LD, FBD, user FBs and functions, UDTs, arrays | **Maps** (§2) |
| Tasks: interval / continuous | **Maps**: cyclic interrupt OBs / OB1 |
| Manifest tags | **Maps**: one global DB; a PLC tag table for I/O-bound tags |
| Live values, write, RUN/STOP, diagnostics | **Maps** via the Web API (§4) |
| Ladder overlay | **Maps** for named operands, since values arrive by name. Power flow inside a rung is shown only if the writer keeps it in statics (an option, at a memory cost) |
| HMI, alarms, history, Sparkplug publish | **Maps**: `naut siemens serve` hosts them against the CPU's values |
| Download of a change | **Keeps the data when no layout changed** (#1341, §3.5 "Data layout"). A download loads only what changed (`SoftwareOnlyChanges`): a body change loads in RUN and keeps every value, retained or not. A layout change needs `--reset-data`, and the plan names the data blocks it reaches. There is no warm reload with state migration |
| Force | **No direct mapping** (D4). The Web API writes but does not force, and Siemens' own force is I/O-only and a TIA online function. D4: in v1 `/api/forces` answers 501, as the Logix facade does. The opt-in override layer for I/O-bound tags comes after the loop works, and it is required. A write is never called a force |
| SFC | **Maps** (#1302): the chart is written as the ST state machine nautilus runs (`sfc.TranspileWithLines`), so step flags, `Step.T` and the timed qualifiers' timers are statics and TONs of the program's FB, named as in nautilus (`_S_<Step>_X`). A body-only edit loads in RUN and keeps the active step; adding a step changes the FB's layout and needs `--reset-data`, which restarts the chart. GRAPH may come later as an option |
| Field drivers (Modbus, OPC UA client, EtherNet/IP, MQTT, IT) | **Do not map**: they run in `naut`. `naut check --target siemens` refuses them. The CPU's I/O comes from its local modules and its PROFINET devices |
| Tests | `naut test` runs on nautilus in virtual time. `naut test --target siemens` replays the same scenarios on the CPU in real time |

**Built (deploy, #789):** `naut siemens deploy [dir]` (`cmd/naut/siemens_deploy.go`).
Without a flag it builds and compiles only: nothing reaches the CPU and
the TIA project is not saved. The steps:

1. **Check.** The writer runs on `siemensWriterInput` (the same input
   `naut check --target siemens` uses), and the station's problems are
   reported too. Any diagnostic stops the deploy before tiad hears of it.
2. **Station and secrets.** The station comes from `target.siemens.station`,
   with PROFINET references expanded (`expandProfinet`). The GSDML date is
   a constant (`siemensGSDMLDate`): a deploy never reads the clock,
   because a new date is a new GSD to TIA. Secrets come from the
   environment, or `NAME_FILE`, and a refusal names the variable:
   `NAUTILUS_SIEMENS_CONFIG_PASSWORD`, `NAUTILUS_SIEMENS_FULL_ACCESS_PASSWORD`,
   `NAUTILUS_SIEMENS_PROTECTION_PASSWORD`, and
   `NAUTILUS_SIEMENS_WEB_PASSWORD_<USER>` for each web user
   (`NAUTILUS_SIEMENS_PASSWORD`, or `NAUTILUS_SIEMENS_PASSWORD_FILE`, for
   `online.user`, and for `naut siemens diag` and `serve`).
3. **With `--download`, the CPU's deploy record first.** The newest record
   that may have loaded is verified (`POST /v1/deploys/verify`) before the
   deploy opens its own session. A CPU that compares different, or a
   broken archive, means the CPU was changed outside nautilus. The deploy
   is then refused without `--accept-outside-changes`, which the plan names
   and the download journals in the deploy record (`outsideChanges`, §3.5).
   A CPU with no record is no refusal: the plan says plainly that what it
   runs is replaced.
4. **The project.** The deploy opens `projects/<name>/<name>.ap21` as last
   saved and PUTs the station. With none, a first deploy to a CPU that
   already runs a program adopts that CPU's own project (`--adopt`, below);
   otherwise it creates the project from the spec. The project is saved
   only after a successful download, so the next deploy builds on what the
   CPU runs. Its OB steps then show `kept`, or `recreated` with the old and
   new cycle, and prune finds blocks that are gone. The first PUT on an
   opened project compares the spec with the project as found and says
   `station: no change` when nothing it writes differs (§3.4). A download
   that loaded hardware leaves the spec it loaded in the work dir
   (`naut-src/<name>/station.json`). The next plan says from it whether
   the spec changed, and so whether the hardware may differ from the
   CPU's. It is a hint for the plan, not a check.

   **Refused up front, naming the fix.** A new project cannot load
   software only onto a CPU that runs a configuration: its hardware,
   users and devices differ (the spec's defaults are access control with
   the user `nautilus` and password protection). So `--download` of a new
   project without `--hardware` is refused before anything is created,
   naming `--adopt` and `--hardware`. `keep` (access control or
   configuration protection) in a new project would keep nothing, and
   TIA's compile refuses it; it is refused before anything is created,
   naming `--adopt`, build-only too. A build-only deploy of a new project
   prints a note saying the same.
   **Adopting the CPU's project (#1272).** `--adopt` names where the
   CPU's project comes from; it is never guessed:
   - `--adopt FILE.zap21`: a project archive (TIA's Project > Archive).
     Customers usually have their TIA project, so this is the first
     choice. The file goes to the agent's work dir and
     `POST /v1/projects/adopt` makes it this deploy's saved project.
   - `--adopt last-deploy`: the archive of the CPU's last deploy record.
     With `--download`, the CPU must compare equal to that record (the
     verify of step 3).
   - `--adopt upload`: an upload of the CPU's program into a project of
     the deploy's (read-only, but it reaches the CPU even without
     `--download`; `--trust-unverified-certificate` answers the upload's
     TLS question trusted, blindly; with `--trust-certificate`, the
     upload trusts only that certificate and makes no device pin, §3.8).
     The project the upload goes into
     holds only the spec's CPU, unprotected and keeping access control,
     since the upload replaces its station.

   The deploy keeps a record of the adoption beside its sources
   (`naut-src/<name>/adopted.json`: source, sha256, by, at, whether a
   download took it, whether the adopt finished). The record is written
   unfinished before the adopt starts and finished after: a project an
   adopt left behind (naut died, the agent failed part-way) is never built
   on until `--adopt` runs again. The adopt sends the deploy's CPU address,
   and the agent refuses a project whose CPU is elsewhere. An adopt also
   removes the station record of an earlier hardware load
   (`station.json`), which says nothing of the adopted project.

   With `--download`, an adopted project that no download took yet is
   compared online with the CPU as adopted, before the spec is applied and
   before anything is imported. The compare must be with the deploy's CPU
   (its reported `address`) and equal; anything else is refused (an
   archive of another state, or of another CPU, would put other blocks on
   this one), naming `--adopt upload` or a current archive. The compare
   covers the software only (tiad cannot compare hardware or users
   online). So the plan says `project: adopted from ...` and
   `station: as adopted: ... taken as the CPU's (the compare covers the
   software ...)`, `as uploaded from the CPU` for an upload, with the
   hardware not loaded. A deploy whose apply changes the station says so
   and that the hardware may differ, and once a software-only download
   took such a change, so do all later plans. Once a download took the
   adoption, later deploys build on it, and `--adopt` is refused. Before
   that, `--adopt` again replaces it. `--adopt last-deploy` on a CPU that
   does not compare equal to its last deploy is refused as an adopt, before
   the outside-change refusal. Foreign blocks, users and devices stay as
   found: adoption changes nothing in the project but its name and place.

   **The CPU's last deploy is another project's.** When the CPU's newest
   record loaded another project than this deploy's saved one (a restore,
   another deploy), the saved project is not what the CPU runs. The
   download is refused as a change outside it, and
   `--accept-outside-changes` journals the accept with the verdict
   `other-project`, naming that deploy.
5. **Software.** The sources go into the group (`target.siemens.group`) with
   the writer's OBs as `obs` and `prune`. Each OB step is printed.
6. **Compile.** Hardware and software are compiled. Each message is printed
   against the nautilus file and line it came from: `CompileMessage.Block`
   reads the block and body line, and `writer.Output.Locate` maps them
   through the writer's line map, including the LD/FBD lowering. A
   message with no line is reported against the block's file.
7. **Plan and confirmation.** Nothing has reached the CPU before it but
   the verify's read-only compare. The plan lists the last-deploy verdict,
   the station (new, changed since the last hardware load, or the same)
   and whether hardware is loaded, the OB steps, that the download is
   announced, and every answer the download will give, in words. A "no"
   says what follows when TIA asks it: cancelled with nothing loaded, or,
   after a stop, in doubt with the CPU possibly left in STOP. The operator
   types `yes`, or passes `--yes`, which answers exactly what was printed.
   Acting answers each have a flag and are never implied:
   - `--reset-data` (`resetData: true`, #1341): the load may return data
     blocks to their start values, retained ones included. The data
     layout check (§3.5 "Data layout") says when a download needs it,
     before the plan; the refusal names why and the data blocks, and
     prints the command to rerun with `--reset-data --allow-stop`
     (without `--yes`). With `--allow-stop` too, TIA's reinitialize
     check, which stops the CPU, is answered yes;
   - `--allow-stop` (otherwise `stopCpu: false`), only with `--reset-data`;
   - `--start` or `--no-start`, one of them always (TIA's start-after
     acts, also on a CPU that was in STOP before);
   - `--hardware` with `--attest-hardware "<statement>"`, plus
     `--cpu-access-control disabled|enabled` for a user-management reset;
   - `--trust-certificate`.

   `consistentDownload`, `alarmTexts`, `allBlocks` and
   `identificationDataLoadNothing` are answered up front (§3.5), and
   `userManagementKeepOnline` for a `keep` CPU; otherwise user management
   is unanswered, and the plan says so.
8. **Dry run, only with `--dry-run`, after the confirmation.** It reaches
   the CPU too, and a TIA that asks no check loads during it, so it never
   runs unasked or before the yes. `tiad.Openness` refuses every dry run
   until S2b, and the deploy prints the refusal. A stop or reinitialize
   the dry run shows, and the flags do not allow, stops the deploy there.
   A dry run that may have loaded is compared on the session, reported,
   and the deploy stops.
9. **Download.** It carries `source {commit, hash}` (the project's git
   commit, left out when the project has uncommitted changes, and the
   sha256 of the sources sent). Only the agent's refusals before the CPU
   (`bad_request`, `decision_required`, `declined`, `not_compiled`, `gate`,
   `busy` and the like, never fatal) count as nothing loaded; any other
   failure, a reply the client cannot read included, is in doubt. Success
   needs `downloaded` and `compareEqual`. Afterwards the deploy
   checks that every block it generated is among the compare's `blocks`.
   It prints the deploy record (archive, DownloadId, source) and the CPU's
   state, plus the hardware warning when hardware was loaded, and then
   saves the project. An `outcome_unknown` compares again on the same
   session, prints `actingAnswers` and the state, and never says done.

The NDJSON route for the extension's Download button comes later. It will
call the same steps.

**Built (verify):** `naut siemens verify [--deploy ID] [dir]`
(`cmd/naut/siemens_verify.go`). It asks whether the CPU at
`target.siemens.station.cpu.address` still runs a deploy. By default the
deploy is the newest record that may have loaded the CPU (`--deploy` names
another one). The call is `POST /v1/deploys/verify`: TIA Portal's own
online compare, through Openness, on a copy of that deploy's archive.
It is read-only and reaches the CPU. It prints the deploy, the blocks the
compare saw, any differences and the verdict. It exits 0 only on equal. A
different verdict on the CPU's latest deploy says the CPU was changed
outside nautilus. An older deploy names the latest one instead. A broken
archive, a record whose CPU is another address, an open session (tiad
holds one project at a time) and a verify that left its session open
each exit 1 and say why. The password, when the CPU asks credentials
going online, comes from `NAUTILUS_SIEMENS_FULL_ACCESS_PASSWORD`.

**Built (pull, check only):** `naut siemens pull --check [--json] [dir]`
(`cmd/naut/siemens_pull.go`, slice 3 of the pull). It reads two exports and
compares them with `siemens/scl`:

- **The baseline** is the XML export of the last deploy's archive
  (`POST /v1/projects/adopt` with `deploy`, open, export, close), not what
  the writer makes of the project today. So a local edit or another `naut`
  version is never a change on the CPU, and what TIA respells (the
  Windows-1252 reading of a comment's `±`) is on both sides.
- **The CPU's side** is an upload with `trustCertificate` into a project
  made from the station spec, then an export. Never into the adopted copy,
  whose own certificate an upload refuses to compare a pin with.
- Both are scratch projects (`<name>.pull-deployed`, `<name>.pull-cpu`; a
  deploy's project name has no dot), closed without saving. They stay on the
  agent and the next check replaces them. Each run exports into a directory
  of its own, so files an interrupted run left are never in the way.
- An agent from before #2218 is refused before anything is asked of it.
- A block is `CHANGED` when `scl.Diff` finds a difference, or an OB's cycle
  time, phase offset, event class or number differs (`Block.Info`, which
  `Diff` leaves out), or when the two XML files differ in anything but their
  export time. `SAME` is never more than TIA's two exports being alike.
- **Not compared:** what the export of `BlockGroup` and `TypeGroup` does not
  hold (tag tables and user constants, software and safety units, technology
  objects), hardware, users and certificates. A block TIA refuses to export
  fails the whole check.

**Built (pull, writing the ST):** `naut siemens pull [--json] [dir]`
(`cmd/naut/siemens_pull_write.go` and `siemens/importer`, slice 4). It reads
the same two exports, plus what the writer makes of the project today, and
brings what only the CPU changed into the project's `.st` files. On the CPU
it reads only.

- **Who changed a block:** the CPU's side is compared with the last deploy's
  archive, the project's with what that archive holds. After a pull both are
  compared with the hashes the pull left in `siemens-pulled.json`, until the
  next deploy; so are they once a pull finds that both say the same. Only the CPU: `TAKEN`. Only the project: `KEPT`. Both, and not
  to the same program: `STOPPED`. One block `STOPPED` and no file changes
  (exit 5). A deploy whose load is in doubt is refused before the upload: the
  CPU may still run the program before it.
- **Merge:** the CPU's block is aligned with the writer's, statement by
  statement, and only the smallest piece that differs is replaced: a
  constant, a condition, a stored value, a statement, an arm. Which ST
  statement a written line is of comes from the writer's own line map, asked
  of the file with every statement on a line of its own. The rest of the file
  stays byte for byte, and a comment that would go with a statement stops the
  pull.
- **Translate** (the first cut): tags and variables, constants, assignments,
  `IF`, `CASE`, the 64-bit wrap of an integer store, conversions, the guarded
  divisions, a timer's `Q` and `ET`, comments. Of a call or a loop only a
  changed constant. Everything else stops the pull and names the line.
- **Prove:** the new ST is written to SCL again, the whole project, and every
  block must be what the CPU has; a block the CPU did not change must not
  change either. Merge and translate are not trusted, only this is. The one
  place that decides what is the same is `siemens/importer/same.go`, with its
  list of forms that are taken although we write them otherwise, each said
  in the output:
  - `n := n + 1` without our 64-bit wrap: `+`, `-`, `*` only, every operand
    of the target's own type. The low bits are then the same whichever way
    it is computed; that the CPU keeps them on an overflow is not measured,
    so the output says that a result beyond the type may differ;
  - a timer's `Q` or `ET` read from the timer and not from its latch, only
    below a call of it that runs in every scan of the block;
  - `x += y`;
  - comments, which the writer does not send.
- **Not taken yet:** a declaration, a tag (`STOPPED`, with the lines for
  `nautilus.yaml`), a block of the project's library (the writer does not say
  which of its lines a block is from), a ladder, function block diagram or
  chart, a block that is new or gone.
- **The next deploy** still needs `--accept-outside-changes`: it compares the
  CPU with the last deploy's archive (slice 5).
- The tests edit every writer golden on the CPU's side, a statement at a time
  and a constant at a time, with TIA V21's own exports of them, and pin how
  many a pull takes (`siemens/writer/pull_test.go`).

**Built (show, viewing only):** an agent started with `TIAD_UI=1`
(`install-tiad.ps1 -Ui`) runs TIA Portal with its user interface on the
logged-on console desktop. `POST /v1/sessions/{id}/show` then opens a
block of the session's project in TIA's own editor (§3.4). Such an agent
refuses every download, dry runs included: a click or a modal dialog in the
visible Portal could change or stall a load. Restart the agent without
`TIAD_UI` to download.

`naut siemens show <block> [dir]` (`cmd/naut/siemens_show.go`) drives it.
It opens the project the last deploy saved and shows the block (TIA's
name, such as `naut_main`) in TIA's editor. An agent without the window is
refused before anything opens, and the refusal names `install-tiad.ps1
-Ui`. The project stays open, so another show reuses it, and `--close`
closes it. A show of a block the project lacks closes the session only
when that show opened it. `--online` also takes the project online to the
CPU in TIA's window (`POST /v1/sessions/{id}/online`, §3.4). TIA's project
tree then shows its own online/offline compare, and the device its state,
the proof a person can see that the CPU runs what was deployed. It goes
online read-only and stays online until `--close`, which goes offline
first. For a demo, the order is: deploy, `naut siemens verify`, then
`naut siemens show --online naut_main`. The verify needs the agent
free of sessions, and the show keeps one open.

## 2. Codegen

**Everything is emitted as SCL source, LD and FBD included.** Nobody opens
TIA, so the shape of the code inside TIA matters only for a later handover.
Native LAD (SimaticML FlgNet) is D3.

| nautilus | SCL / TIA |
|---|---|
| Program | FB `"naut_Main"` with an instance DB `"naut_Main_DB"`, called from its task's OB `"naut_OB_main"`. Every generated block name carries the block prefix (below) |
| Each task (`scan:`) | A cyclic interrupt OB at its cycle, 1 ms to 60 s: OB30 to OB38, then from OB123. nautilus copies shared tags in at a task's scan start and commits what the scan assigned at its end (runtime/scanview.go); the writer does the same per task (#1300, siemens/writer/tasks.go): a tag two or more tasks name is read and written in a per-task copy (`naut_Scan_<task>`), copied in by the OB before the FB call, and committed after it under per-member / per-bit "assigned" flags. Every OB keeps TIA's default priority (13 on V21, measured 2026-11-23, equal for OB30/31/123), so no task OB preempts another; rate-monotonic priorities with the copy under DIS_AIRT are the follow-up. nautilus has no free-running task, so there is no OB1 |
| Manifest tags | Global DB `"naut_Tags"` (optimized), the Web API symbol `"naut_Tags".Level`. Members are visible and writable to Web API/HMI/OPC UA *(verify the attribute spelling in SCL source)* |
| I/O-bound tags | PLC tag table, `%I`/`%Q` addresses from the station spec |
| UDT | Every STRUCT the written SCL reaches is a PLC data type `"<prefix><Name>"` (a `.udt` source, `TYPE … END_TYPE` with the members' initial values), each after the types it holds and all ahead of the blocks; tiad generates them into the data types group named like the block group (D1b, #1301). Variables, tags, members and pins name the type, so a user FB's STRUCT pin and a function's STRUCT result work. A tag's `init:` map is written as BEGIN-section assignments in the tags DB (`WL101.Pump.Run := TRUE;`, kept by TIA V21). A type takes a name like a block (TIA's one name space), and needs the block prefix. A function writing its own STRUCT input is refused: TIA passes it by reference |
| User FB / function | The project's FUNCTION_BLOCK → FB `"naut_<Name>"`, each instance a multi-instance in the block that declares it (`m101 : "naut_MotorStarter";`, `#m101(...)`), so its data lives inside the caller's as in nautilus. FUNCTION → FC with its return type; the body works on a temp named like the function, sets every local first (an FC's temps start undefined, nautilus starts each call afresh) and copies the result to the return value at the end and at each RETURN. Only the blocks a program reaches are written, callees first (TIA generates a block only once those it instantiates exist, measured on V21). Arguments are stored as nautilus stores them (store rule, `=>` as an assignment after the call); a VAR_IN_OUT is TIA's InOut. `VAR CONSTANT` → SCL `VAR CONSTANT`; a library's global constant → a `VAR CONSTANT` copy, same name, in each block that names it (a PLC constant tag table is the later native form) (#1301, D1) |
| TON TOF TP R_TRIG F_TRIG | The IEC instructions as multi-instances (`TON_TIME`, …); the members already match (`.Q` `.ET`). An S7-1500 IEC timer updates `Q`/`ET` on every read, not only at its call (bench 1510SP, #1385), where nautilus returns the last call's values: each timer `t` gets a static `"<prefix>t_last" : Struct Q : Bool; ET : Time; END_STRUCT` beside it (a number after it if the block declares that name), its call binds `Q =>`/`ET =>` into it, and every read of `t.Q`/`t.ET` (in the block, or from a caller through `m.t.Q`) reads the static, so the program touches the timer only through its call and the instance's own `Q`/`ET`, which the Web API reads (`Output.Symbol`, `naut siemens serve`), hold the last call's values too; an `=>` binding of the timer's own call is an assignment from it after the call. A write to a timer's `Q`/`ET` is refused. A timer in a program's `VAR RETAIN` goes in the plain VAR section with its latch, as nautilus starts every clock block over (siemens/writer/timers.go) |
| CTU CTD CTUD | An `IEC_LCOUNTER` multi-instance (nautilus's counter value is its 64-bit int), called by its method: `#c.CTU(CU := …, R := …, PV := …)`, `#c.CTD(CD, LD, PV)`, `#c.CTUD(CU, CD, R, LD, PV)`, every input in that order, one the call leaves out as the counter's own member (`R := #c.R`), which keeps its last value as nautilus does. CTU's `Q` is `.QU`, CTD's `.QD`; an `=>` binding is read after the call (TIA takes none at the method). TIA V21 refuses `CTU_LINT`/`CTD_LINT` (their `.Q` is "not defined", and a LINT variable as PV is an "invalid data type"); the method form compiles, and on the bench 1510SP behaves as nautilus's counters do (#1338, #1371; `siemens/writer/testdata/instances`) |
| PID | nautilus's own PID as an SCL FB `"naut_PID"` (`siemens/writer/pid.scl`, a line-by-line twin of `lang/ir/builtins_pid.go`; TIA's PID_Compact and CONT_C behave otherwise), each instance a multi-instance like a user FB's. Pins as nautilus names them, LREAL where nautilus's are REAL (nautilus's REAL is 64-bit), `"DT"`/`"DB"` quoted; dt when DT is 0 from RUNTIME on the instance's own MEM. Never retained: a program's `VAR RETAIN` PID goes in its plain VAR section, as nautilus starts every clock block over. Proven on the bench CPU (D2, #1301; "PID" below) |
| SR RS | Written inline as set/reset logic on a static, since they are believed to be LAD/FBD boxes that SCL cannot call *(verify)* |
| Elementary types, arrays, structs | Direct. DT becomes one of DT, LDT or DTL, chosen and documented *(verify each on FW 3.1)* |
| `VAR RETAIN` | Retentive members *(verify the SCL source syntax for per-member retain)* |
| `dialect: siemens` (reserved) | Siemens-semantics blocks, only where no IEC form exists |

**The block prefix (#789).** `target.siemens.block-prefix` (default
`naut_`) is put in front of every block, DB and tag table the writer
generates: the program FB, its instance DB, the tags DB and the OBs, and
every reference to them inside the SCL (`"naut_Tags".x`, the
`"naut_Main_DB"()` call). Without it, `PROGRAM Main` became FB `"Main"`,
which collides with the `"Main"` [OB1] TIA gives every CPU and with a
customer's blocks on adoption (§2a). The Web API symbols follow
(`"naut_Main_DB".count`), and `naut siemens serve` browses the prefixed
tags DB by default. The prefix must be an SCL identifier start (letters,
digits and `_`, not beginning with a digit). An empty prefix is refused by
`naut check` for now; leaving it out gives the default.

The rules:

- **Compute what nautilus computes, or refuse.** A semantic difference is
  either written exactly or refused at check time; it is never a warning.
  nautilus's own lowering runs first, so what nautilus cannot run is
  refused before anything else.
- **Integer arithmetic** is 64-bit in nautilus, wrapped only at the store
  (#800). The writer widens every narrow operand to LINT and wraps
  explicitly at the store, an argument of the project's own FB or
  function included (nautilus stores an argument by the same rule). A
  conversion converts the 64-bit value (lang/ir conversions.go: `TO_<int>`
  wraps as a store, `A_TO_B` wraps to A first), SEL, MIN, MAX and LIMIT
  pass it through to a 64-bit caller, and a FOR bound is computed into a
  LINT temp (#1305 B1). Where it cannot (an input of a standard block, an
  argument of another standard function, a CASE selector, a REAL target,
  a FOR step), integer arithmetic is refused.
- **LReal literals** (#1429): TIA keeps 15 significant digits of a
  literal (bench: 3.141592653589793 compiled to 400921FB54442D11, π is
  …2D18). An LREAL literal that a 15-digit round trip does not reproduce
  is written `LWORD_TO_LREAL(16#…) (* decimal *)` wherever it is an LREAL
  (pw.lreal: an LREAL store or argument, arithmetic or a comparison with
  an LREAL operand, a call that returns an LREAL, ATAN2's LReal formals;
  lreal.go). A REAL needs 9 digits and is written as it is. A start value
  is one literal, so one that 15 digits cannot reproduce is refused.
- **Integer ABS** is integer arithmetic (lang/ir builtins.go: computed,
  ABS of an INT at -32768 is 32768): `ABS(<LINT>)` at 64 bits, the store
  wraps (#1305 B2).
- **EN/ENO** (lang/st lower_eneno.go) is written as nautilus lowers it:
  `IF <EN> THEN <call or assignment>; ENO := TRUE; ELSE ENO := FALSE;
  END_IF;` (eneno.go), before the statement's own hoisting, so the
  arguments, their checks and a FUNCTION that can fault run only under
  the gate. TIA's ENO is never wired.
- **ATAN2** (Go's math.Atan2; TIA has none) is a generated LReal FUNCTION
  `naut_ATAN2` (atan2.go) with Go's special cases in Go's order and
  float64's π constants; signed zeros through LREAL_TO_LWORD.
- **Partial access** (#1305 B3) is TIA's slice access (`.%X`, `.%B`,
  `.%W`, `.%D`), which numbers parts from the least significant bit as
  nautilus does (lang/st lowerPartial; bench 2026-11-27, every byte and
  word of 16#01020304). A part of a part is flattened to one slice
  (`w.%W1.%B0` is `w.%B2`, naut-lead ruling). TIA has no slice as wide as
  its variable (`Dx.%D0`: "Invalid access") and no `.%L`: such a part
  reads as the variable, or its bit pattern (`DINT_TO_DWORD`,
  `LINT_TO_LWORD`); writing one of another type is refused. In 64-bit
  arithmetic a part is widened as a BYTE/WORD/DWORD variable is. A shared
  tag's byte or word write flags every bit it covers, so copy-out lands
  only those and another task's byte of the same word survives (bench:
  two tasks, 80 bracketed samples).
- **FOR** is TIA's own FOR only where it provably ends on the CPU
  (constant start, end and step that run at least two passes, end + step
  inside the variable's type; TIA refuses to compile a constant FOR that
  never runs, bench 11-27, and one from a value to itself is not proved),
  run over a temp of the variable's type (`naut_for_v`) whose value the
  variable takes first thing in the body, so body writes do not steer it;
  after the loop the variable takes the exit value, a constant there. Any
  other FOR is a LINT counter loop (`naut_for_c/e/r`, siemens/writer
  forloop.go) that decides whether to continue before it steps, so it
  never runs a pass past the end, and stores the counter, wrapped to the type, after
  the loop. Both keep nautilus's semantics (lang/ir vm.go, #1427: bounds
  evaluated once, the counter decides the next pass, a pass outside the
  variable's type faults the scan like an index out of bounds, the exit
  value is the first value that failed the test wrapped to the type, start
  when no pass ran, step 0 faults). A loop its body EXITs sets a flag
  (`naut_for_x`) so EXIT keeps the pass value. A LINT counter steps past
  LINT's range by wrapping, in an order whose partial sums stay in LINT.
- **What it does not translate yet is a writer gap,** never a rule for
  the person: the diagnostic reads "the Siemens writer doesn't translate X
  yet (#N)", N the issue that closes it. B #1299 (closed: structs and
  their start values are written, the library is in scope; enumerations
  are written as their integer and arrays as TIA's Array with checked
  indices, below); C #1300
  more than one task (written since C: per-task copies of shared tags);
  D #1301 (closed: the project's FUNCTIONs, FUNCTION_BLOCKs, dialect
  blocks such as TONR and VAR CONSTANT are written since D1, STRUCT pins
  and results as PLC data types since D1b, nautilus's PID since D2); E #1302 SFC (written since E as the ST state machine
  nautilus runs; GRAPH maybe later as an option, James 11-23); F #1303 STRING and the string
  functions (written since F; a WSTRING or a non-ASCII literal is still a
  gap there), #1375 the conversions to and from STRING it cannot write yet
  (REAL and LREAL text, TIME, bit strings, STRING_TO_BOOL); G #1304 TIME arithmetic and LTIME (written since G: LINT
  milliseconds, a store saturated at TIA's 32-bit TIME and warned, an LTIME
  in nanoseconds; nautilus has no date types); #1305 the rest (ULINT and LWORD
  arithmetic, an instance of the project's block in a
  program's VAR RETAIN, which could hold a PID, …). Real limits keep their own words (a
  task interval over 60 s, a block name collision).
- **Coverage PR A (#789)** writes:
  - bitwise AND/OR/XOR of one integer or bit string type on the bit string
    of its width (`WORD_TO_INT(INT_TO_WORD(a) AND INT_TO_WORD(b))`), a
    literal taking the other operand's type when it holds it; any other
    mix, and NOT, at 64 bits through LWORD as nautilus computes them, the
    store wrapping; NOT stored into its operand's own type at that width;
  - bit access `.3` / `.%X3` as TIA's `.%X3`; bit strings in arithmetic as
    the unsigned integer of their width (LWORD arithmetic is a gap);
  - division and MOD by anything but a non-zero constant through a
    generated FC per type (`"naut_DIV_LINT"`, `MOD_LINT`, `DIV_REAL`,
    `DIV_LREAL`) that answers 0 for a zero divisor, as nautilus does,
    written only when used and first in the file list;
  - TRUNC as `TRUNC_LINT` (nautilus's 64-bit int), `TRUNC_<int>`, the
    overloaded `TO_<type>` as the explicit conversion from the argument's
    type, MIN/MAX of 2 to 32 inputs, MUX of 2 to 32, SHL/SHR/ROL/ROR on the
    bit string of the operand's width (so SHR of an INT is logical, as in
    nautilus), named arguments put in IEC order (`ir.FormalNames`);
  - SR and RS, which TIA has only as LAD/FBD boxes, as a static STRUCT of
    their slots (inputs persist across calls as an instance's do) and the
    latch inline.
  - An untyped manifest tag takes the type a program's VAR_EXTERNAL binds
    it as, as the runtime does (it used to take its init's REAL).
- **Coverage PR F (#1303)** writes STRING as TIA's `String` (254 bytes;
  both count bytes). Measured offline (TIA V21) and on the bench 1510SP
  (FW 3.1), 2026-11-25:
  - the string functions with formal parameters (TIA refuses positional
    ones, LEN aside); CONCAT of up to 32 inputs, a chain of CONCATs as one
    call, since TIA refuses calls nested 8 deep (the general case is
    #1374);
  - a clamp only where the CPU differs: MID, DELETE and REPLACE with a
    position below 1, INSERT with one below 0, DELETE and REPLACE with a
    negative length give an empty string on the CPU, where nautilus clamps
    the argument. The writer clamps it first (`MAX(IN1 := #p, IN2 := 1)`),
    a constant at write time; a length or position wider than INT is
    computed at 64 bits and clamped before it narrows. LEFT, RIGHT, FIND,
    LEN, CONCAT, a position or length past the end, and empty strings
    agree as they are;
  - the integer conversions to STRING through `"naut_STR_LINT"` /
    `"naut_STR_ULINT"`, which drop the `+` TIA writes before a value >= 0;
    BOOL_TO_STRING as `SEL(G := b, IN0 := 'FALSE', IN1 := 'TRUE')`;
  - a literal over 254 bytes is refused (TIA's limit), a non-ASCII one is
    a gap until the code page is measured.
- **PID (D2, #1301).** `"naut_PID"` is `siemens/writer/pid.scl`, a
  line-by-line twin of nautilus's PID, written when a program reaches one.
  Measured on TIA V21 and the bench 1510SP (FW 3.1), 2026-11-25:
  - TIA refuses `DT` and `DB` as names unquoted ("The specified value "DT"
    is invalid"); quoted, as pins and as named arguments, they compile.
    SCL names are case-insensitive, so the twin's temps are `t_…` (a temp
    `pv` is the pin `PV`).
  - An FB's SCL source has no NON_RETAIN section ("The specified value
    "NON_RETAIN" is invalid"): a multi-instance keeps its data with the
    caller's section, and one in a RETAIN section compiles (and would be
    kept). nautilus keeps no clock block across a restart
    (`runtime/retainlocals.go`), so a program's `VAR RETAIN` PID is written
    in its plain VAR section, with a comment saying why, and a project
    block's instance in `VAR RETAIN` stays refused (it could hold a PID).
    On the CPU a STOP to RUN (Web API mode request, no reset) started
    every PID over, nested and moved ones included, while a `VAR RETAIN`
    DINT in the same program kept its value.
  - LREAL pins: with REAL ones, a program binding LREAL tags (booster-1)
    compiled with a "sign or accuracy may be lost" warning per argument;
    with LREAL pins it compiles 0/0, and a REAL tag reading CV gets that
    warning instead, as any LREAL stored into a REAL does.
  - **The trace compare** (the proof `TestPIDTwinMatchesNautilus` asks
    for again whenever `lang/ir/builtins_pid.go` changes): a hand-written
    SCL harness in a cyclic OB (50 ms) takes one row per scan from a DB of
    inputs (400 scans that hit every branch: the first call, MANUAL
    tracking and the scan into AUTO, both anti-windup freezes, DIRECT,
    deadband, RESET, KP 0, KI 0, KD > 0, CV_MIN/CV_MAX 0/0 and swapped),
    feeds three instances of `pid.scl`, and logs every scan's outputs into
    an LREAL array DB, read over the Web API afterwards (the Web API's
    text for a REAL carries 7 significant digits, too few to compare a
    32-bit value exactly; an LREAL comes back whole). The same rows go
    through nautilus's PID `Step` in Go. With DT given, all 400 scans were
    equal, every output to the last bit. With DT 0, the instance measures
    its own dt, which the harness cannot read (RUNTIME's MEM reads back
    null over the Web API), so the replay takes the harness's own RUNTIME
    just before the call: CV within 2.7e-4 relative, and 1.4e-3 on one
    D_TERM near zero, the difference being the microseconds between the
    two RUNTIME calls; SAT_HI/SAT_LO equal on every scan. An instance
    called every third scan agreed the same way (CV within 6.5e-5), and
    replaying it with one scan's dt instead put I_TERM off by 200%: dt is
    the time since the instance's own last call, as in nautilus
    (`TestPIDConditionalCallDtIsSinceLastCall`). A nautilus project
    through the writer (`naut siemens deploy`; a PID with DT bound, one
    nested in a user FB, one declared `VAR RETAIN`) ended with the same
    values as `naut run` gave.
  - **The trace compare again for #1709** (first call in AUTO, the step onto
    the rail, no windup from a CV_MAN past a limit), same CPU and TIA,
    2026-12-29 UTC: 480 scans, the last 80 with steps that cross a rail.
    The three instances with DT given (one of them with CV_MAN held at 150
    and one at -50, past a limit on the first call in AUTO and in MANUAL)
    were equal on all 480 scans, to the last bit. With DT 0, SAT_HI/SAT_LO
    were equal on every scan and CV within 2.2e-3 relative (I_TERM 1.3e-2
    near zero); the dt each step implies was a median of 14 and at most
    46 microseconds from the harness's own. The PID from before #1709,
    replayed on the same log, differed on 34 of the 480 scans of the first
    instance and on 345 of each of the two with CV_MAN past a limit.
  - Where it differs, by design: with DT 0, nautilus measures dt in whole
    milliseconds of the host's wall clock, RUNTIME continuously. Two calls
    of one instance less than a millisecond apart get dt 0 in nautilus (no
    integral step, the derivative reset) and a few microseconds on the
    CPU; a wall clock stepped forward gives nautilus one long dt, which the
    CPU never sees. Bind DT to a task's dt-tag, as the examples do, to
    have neither. "Bit for bit" was measured against nautilus on amd64;
    Go may fuse a multiply and add on arm64, which moves the last bit.
    Not measured on the CPU: NaN or Inf inputs, a KP*KI that underflows
    to 0 in MANUAL.
- **SFC (E, #1302).** A chart goes through `toST` like LD and FBD: its
  ST is `sfc.TranspileWithLines`, the state machine the runtime itself
  runs (`runtime/program.go`), so the CPU runs the same per-scan
  evolution: transitions from the scan's starting step flags, clears
  before sets, step timers, then actions. Every hidden slot is a plain
  static of the program's FB under nautilus's own name (`_S_Fill_X`,
  `_S_Fill_t`, `_q_<Step>_<Target>_<Q>_tmr`); TIA accepts the leading
  underscore. A diagnostic names the `.sfc` line through the transpile's
  line map. `Step.T`, MAXTIME and the timed qualifiers read a TON's `ET`
  or `Q` before its call in the scan, which is exactly what the #1385
  latch makes read as nautilus does. Measured on TIA V21 and the bench
  1510SP (FW 3.1), 2026-11-25 (`siemens/writer/testdata/sfc/README.md`):
  - the nine `lang/conformance/sfc-*` charts compile 0/0;
  - lift-station (five tasks, the chart PumpSequence) compiles with 0
    errors once REAL and LREAL to and from TIME, which TIA V21 lacks ("Tag
    REAL_TO_TIME not defined"; every integer and bit-string conversion
    with TIME compiles), go through DINT: `DINT_TO_TIME(REAL_TO_DINT(x))`.
    Compiled only: no trace covers the conversion; that REAL_TO_DINT rounds
    half to even, as nautilus does, is TIA's documentation. A constant
    beyond 32-bit milliseconds is refused, a variable warned (what the CPU
    stores then is not measured);
  - **trace compare**: all nine in one load, each its own writer output
    (block prefix per chart), a hand-written harness in a cyclic OB at
    40 ms (no chart time constant, 100 ms or 50 ms, is a multiple of it,
    so no timed transition sits on a scan boundary) drives each chart's
    BOOL inputs from a table of 300 scans and logs step flags, BOOL, INT
    and TIME outputs every scan; nautilus runs the same conformance
    projects at 40 ms on the virtual clock (`acceptance`) with the same
    inputs. All 300 scans of all nine charts were equal, TIME outputs to
    the millisecond. The same compare shifted by one scan fails on every
    chart, on the CPU's own log;
  - STOP to RUN (Web API mode request, no reset), with seven charts away
    from their initial step: every chart started over at its initial
    step and the rerun was again equal on every scan, as nautilus starts
    a chart over (its step flags are plain VAR);
  - online edit: a chart held in a step, then a change to one
    transition's condition only (the FB's VAR section unchanged): the
    deploy loaded in RUN with neither `--reset-data` nor `--allow-stop`,
    the step stayed active, its P1 action did not run again, and the new
    condition took effect. Whatever adds or renames a static (a step, a
    qualifier or timed association, a first `Step.T` read, a line added
    above an unnamed transition, whose `_en_t<line>`/`_f_t<line>` carry
    its line) changes the layout, so the check asks for `--reset-data` and
    the chart restarts at its initial step, where nautilus keeps it live
    (documented, not measured; `_en_`/`_f_` could become temps, #616).
- **Arrays (B, #1299)** (`siemens/writer/arrays.go`). An ARRAY is TIA's
  `Array` of the same bounds (any lower bound, several dimensions,
  `a[i, j]`; a[i][j] on a 2-D array is merged), bounds folded as nautilus
  folds them. The bench CPU STOPs on any index out of bounds, read or
  write (randd/siemens-target/oob-1299), where nautilus faults the scan,
  keeps what it wrote, counts LogicErrors and runs the next scan. naut-lead
  ruled (11-26) a guard that mirrors the fault: an index not proved in
  bounds (a literal inside them, or a FOR variable with a constant range
  inside them and a body that never writes it) is computed into a LINT
  temp and checked; out of bounds the block records the fault (flag,
  nautilus line, block) in its own `naut_fault` (a `<prefix>Fault`: a
  static of an FB or program, an output of an FC, cleared first thing)
  and RETURNs. Every caller of a block that can fault (an
  over-approximation: any index; such a block declares `naut_fault` even
  when it checks nothing) reads the callee's fault right after the call,
  takes it over and RETURNs, before the call's `=>` outputs, which
  nautilus stores only when the block finishes. The task's OB reads its
  program's `naut_fault` and counts into the task's record in
  `<prefix>Faults` last, after the copy-out, since nautilus commits a
  faulted scan. The fault never passes through a global (naut-lead,
  #1394): a first version kept one flag in the faults DB, which an OB of
  a higher priority could clear between a lower one's call and its check
  (tiad sets no OB priority; whether TIA's defaults differ by OB number
  is not measured), and a block run by two tasks has no one task's flag
  to name. The checks
  follow nautilus's order of evaluation (lang/ir vm.go): an assignment's
  value before its target; an ELSIF's condition only in its branch; a
  WHILE's before each pass; an FB's inputs one by one into the instance
  (with a check past the first input the inputs become assignments to
  the instance's pins, so a fault leaves the earlier ones copied, as in
  nautilus); a FUNCTION that can fault into a temp, flag checked, ahead
  of the statement. nautilus does not short-circuit, so a check lifted
  above its statement is exact. What would move a check across something
  nautilus does first is refused (#1305): a FUNCTION that writes a tag
  before the check in one statement, an index in an UNTIL, an index in
  an in-out argument (nautilus reads it twice), an in-out bound to a block
  that can fault (nautilus copies it back only when the block finishes;
  TIA passes it by reference), an index in an input of a TIA instruction
  past the first. The printer refuses any index no statement checked.
  TIA hands an FC an ARRAY input by reference, as a STRUCT, so the same
  refusals apply. A shared array tag is copied whole; a write into an
  element of one is refused, since nautilus lands element by element.
- **Enumerations (B, #1299)** (`siemens/writer/enums.go`). TIA has no
  enumerated type. An enumeration is the integer nautilus carries for it
  (`ir.EnumDef`, an int64 value): a DInt, because nautilus's OPC UA server
  serves every enumeration as an Int32 (`opcua/server/value.go` dataType),
  so a client reading the tag from nautilus or from the CPU sees one type
  (Sparkplug sends every integer as Int64, and HTTP shows the member's
  name). A declared base (`(A, B) INT`) is ignored, since nautilus's
  lowering does not keep it. A LInt is used only when a member's value
  needs 64 bits, which nautilus's own Int32 cannot serve either. Each member a block names becomes a VAR
  CONSTANT of that block, `<Enum>_<Member>`, read as `#Mode_Run`. TIA V21
  compiles a local constant as a CASE label and as a range bound
  (`#A..#B`), checked 2026-11-26. A variable named like the constant is
  refused, never shadowed. Start values are the member's number, since
  SCL declarations take a literal. A declaration with no initial value
  starts at the type's initial member, as nautilus's does: tags,
  statics, UDT members and temps, whose reset at the start of each call
  uses the same number. An unqualified member that two enumerations
  declare resolves as nautilus's lowering hints it: from an assignment's
  target, a CASE selector, or a comparison's other side. Anywhere else
  it is refused, with the qualified spellings to write instead.
  `TO_<int>` of an enumeration converts its integer under the usual
  wrapping rule. `TO_<Enum>(n)` keeps n's value, as nautilus does, so a
  source the enumeration's integer does not hold is refused. Converting
  an enumeration to anything other than an integer (`TO_STRING`) is
  #1305.
- **Known divergences, documented rather than refused:** where nautilus
  faults the scan the CPU sets ENO FALSE and carries on. Each is a
  `naut check --target siemens` (and deploy) **warning**, never silent
  (`writer.Output.Warnings`): a MUX or shift at its use site
  (`[siemens/divergence]`); REAL → integer conversions, common and seldom
  provably in range, as ONE summary line per program
  (`[siemens/conversion-range]`, naut-lead 11-23) whose sites `-v` lists:

  | Construct | Warned unless | nautilus | S7-1500 |
  |---|---|---|---|
  | `MUX(K, IN0, …)` | K is a constant in range | K out of range faults the scan | MUX sets ENO FALSE, the scan carries on |
  | `SHL`/`SHR`/`ROL`/`ROR` | the count N is unsigned or a constant | a negative N faults the scan | N is converted to TIA's unsigned count, beyond the width |
  | `TRUNC`, `TRUNC_<int>` (summarized per program) | the argument is a constant in range | a value beyond the integer (or NaN) faults the scan | the conversion sets ENO FALSE, the scan carries on |
  | `REAL_TO_<int>`, `TO_<int>` of a REAL (summarized per program) | the same | the same | the same |
  | `CONCAT`, `INSERT`, `REPLACE` (summarized per program, `[siemens/string-length]`) | the operands are literals of 254 bytes or fewer in all | the result keeps every byte | the result keeps the first 254 bytes, the scan carries on |
  | `STRING_TO_<int>`, `STRING_TO_REAL`/`LREAL` (`[siemens/string-parse]`) | never | text that is not a number (or out of range) faults the scan | the PLC silently uses 0 or a partial number (`'4x'` reads as 4, `'2,5'` as 25.0) |

  Only the out-of-range case differs: the rounding is the same (REAL →
  integer half to even in nautilus, as TIA documents CONVERT and ROUND;
  TRUNC toward zero in both; TIA's side from its documentation, not yet
  measured on a CPU). A REAL source is seldom provably in range, which is
  why those are a per-program count, not a line each.

- Temps have no start value in TIA. nautilus re-sets a temp to its init on
  every scan (#203), so the body starts by assigning each one.
- Generated state lives in DB members (FB statics), never in temps, so the
  Web API can read it.
- Diagnostics use the Logix writer's shape, `Diag{Rule, Line, Message}`, and
  the rule IDs are `siemens/<rule>`.
- The writer consumes the parsed project. It does not change `lang/st`.

**Built (check):** `naut check --target siemens` runs the writer itself
on the project, so check and the deploy share one rule table by
construction. A project with a `target: siemens` section gets it without
the flag. The CLI reads the manifest into the writer's input in one
place (`cmd/naut/siemens_input.go`), which the deploy will reuse: task
names and the default scan as the runtime gives them, tag types by the
runtime's rule (`type:`, else what `init:` implies), and retain where the
runtime keeps a tag (with a `retain:` section, every setpoint and every
`retain: true` tag; without one, none). A memory-only instance (#1458
slice 17c, one-struct-model §14) is the tags DB element of its PLC data
type, with its `set:` as the start values (`BEGIN` lines, an index counted
from the array's own lower bound). It is in `VAR RETAIN` when every memory
member is retained, and in plain `VAR` when none is (no `retain:` section,
or every leaf `memory: initial`). A data block retains a PLC data type
element whole, so an instance that mixes them is refused as a writer gap
(#1560). A `null` element in a start value's list is left at the type's
start value, as the runtime seeds it. A diagnostic with no source line
(a task, a block name) is reported against the manifest. Not yet: the
refusal of field drivers (§1's table).

**A hardware config is part of every download.** It holds the web server
and its user, the CPU's address and the modules. It comes from a
declarative *station spec* (§3.3) under `target: siemens` in `nautilus.yaml`.

**One station spec per CPU.** A download replaces the whole hardware
config, so two projects aimed at one CPU erase each other. The shared bench
CPU has exactly one spec, in `examples/siemens-bench`, and the PROFINET
work owns its `profinet:` section (#723).

## 2a. Adopting an existing project (D5)

Adopting an existing TIA project is what lets nautilus drive a legacy PLC.
It is the Logix pattern: import, edit in nautilus, write back, download
only what changed, and verify that nothing else moved.

**Ownership.** An adopted project declares the blocks nautilus owns.
Everything else is carried through untouched, and the online compare after
a download must show it unchanged.

**Where the project lives.** Its source of truth is in the repo: the
project archive as last uploaded or committed, plus the nautilus sources
for the owned blocks. Each deploy then:

1. opens the archive on a fresh clone;
2. replaces the owned blocks;
3. compiles;
4. downloads only what changed;
5. runs the online compare.

| TIA block language | v1 | Full adoption needs |
|---|---|---|
| SCL | Import → nautilus ST, edit, write back as SCL, download that block only. Logic equality after the round trip (formatting may change) | A tolerant SCL front end (`#`, `"quoted"` globals, `REGION`, instruction names) over the existing ST parser |
| LAD, FBD | Imported for viewing and live monitoring, never written. Editing one is an explicit opt-in conversion to SCL, which changes its language in TIA | SimaticML LAD/FBD reader, then a writer, sized by how much of a real project is LAD (S3) |
| GRAPH | View-only later; untouched | A GRAPH reader |
| STL | Untouched; viewable as text | None planned |
| F-blocks, know-how-protected blocks | Never touched. A deploy that would change one refuses | — |
| Hardware config, tag tables, UDTs, global DBs, technology objects, HMI, libraries | Preserved as they are | Per-object import later |

## 3. tiad: the Openness agent

### 3.1 Process

A C# agent on a Windows VM built from the `STACK=tia` golden image. It runs
TIA Portal Openness without a user interface (with one under `TIAD_UI=1`,
for viewing only) and serves JSON over HTTP. It copies `logixd`, the Logix
agent:

- **Stateless across clones (D1).** The TIA VM is recreated from the golden
  image, so tiad keeps nothing that must survive a clone. Every deploy
  rebuilds the TIA project from what naut sends: the station spec and
  sources, plus the project archive for an adopted project. The work dir is
  scratch, and anything worth keeping (exports, uploads) goes back to naut
  as files and into git.
- **.NET Framework 4.8.** The Openness assemblies do not load under modern .NET.
- **Interactive scheduled task at logon, not a service.** Clones boot
  logged in. TIA and its licence manager are assumed to behave like
  FactoryTalk does in session 0 *(verify)*.
- **Installed from source** by `install-tiad.ps1`, because
  `Siemens.Engineering.dll` exists only where TIA is installed and is never
  redistributed. The installer:
  - adds the account to the "Siemens TIA Openness" group;
  - writes the Openness allowlist entry for tiad's executable after every
    build: the Openness allowlist entry TIA requires (path, timestamp and
    SHA-256 hash of the exe) under `HKLM\Software\Siemens\Automation\Openness\AllowList`.
    That no consent dialog then appears is verified at the first TIA start.
- **Agent-side config, never in requests:**

  | Variable | Default | Purpose |
  |---|---|---|
  | `TIAD_ADDR` | `http://127.0.0.1:8190` | Listen address |
  | `TIAD_TOKEN` | — | Bearer token, or `TIAD_TOKEN_FILE` naming a file that holds it. Required: the agent refuses to start without one, on loopback too, since any process or browser on the machine reaches loopback |
  | `TIAD_WORKDIR` | `C:\tiad-work` | Every path in a request is relative to this |
  | `TIAD_TARGETS` | — | The only CPU addresses tiad will go online to or download to |
  | `TIAD_PGPC_INTERFACE` | — | The NIC TIA uses to reach the CPUs |
  | `TIAD_SESSION_IDLE` | `1h` | The idle reaper closes a session unused this long (a Go duration). The clock starts when a call ends; a session with a call in flight is never closed |
  | `TIAD_RETIRE_WATCH` | `3m` | How long a retire of a TIA instance that trusted blindly may take before tiad counts TIA as gone (§3.8; a Go duration, at most `1h`). TIA's dispose has no bound of its own |
  | `TIAD_MAX_FILE_BYTES` | 1 GiB | The largest file a put takes (413 beyond it) |
  | `TIAD_NO_TIA` | — | `1` fails the `tia` gate, so no call can start TIA. tiad is installed and tested this way before a clone's trial may start |
  | `TIAD_UI` | — | `1` starts TIA Portal with its user interface, for viewing only: `show` opens a block in TIA's editor, and every download is refused (§1, "Built (show)"). Anything but `1` or unset refuses to start |

- **No browser ever calls tiad.** A request that carries an `Origin`
  header is refused (403), whatever token it has. A JSON body must be
  `Content-Type: application/json` and a file `application/octet-stream`
  (415 otherwise), because a browser sends `text/plain` across origins
  without asking first.
- **Client side:**
  - naut finds tiad through `NAUTILUS_TIAD_URL`, then `--agent`, then the
    manifest's `target.siemens.agent`.
  - The token comes from `NAUTILUS_TIAD_TOKEN`, or from the file
    `NAUTILUS_TIAD_TOKEN_FILE` names (a copy of the agent's token file).
  - The token is never a command-line flag, since argv is visible to every
    user on the machine, and never in the manifest.

### 3.2 Envelope, sessions, errors

Calls are synchronous. The envelope is logixd's:

```json
{"ok": true,  "data": {}, "events": [{"kind": "info", "source": "compile", "message": "..."}]}
{"ok": false, "error": {"kind": "decision_required", "message": "...", "fatal": false}, "data": {}, "events": []}
```

A session is an open project. The agent holds one at a time. TIA V21
opens one project per instance (#616), and refuses a second only after a
create has replaced its directory. So tiad refuses up front, with `busy`,
and nothing is touched. It refuses:
- a create or an open while a session is open. The refusal names it
  (`data.openSession`, `data.openProject`). If that session is still
  opening, try again once it is open. If its close failed, close it again,
  or restart the agent;
- a create or an open while a closed session's project is still closing
  in TIA. This refusal names no session.

Close the open session first. A create whose cleanup close fails (after
TIA refused the station) keeps its session, broken, because TIA may still
hold the project. A failed create or open retires a TIA instance that
trusted blindly once no session is left (§3.8). Opens are serialized, and an idle reaper
closes forgotten sessions. `fatal: true` means the session is gone.

| `error.kind` | HTTP | Meaning |
|---|---|---|
| `bad_request` | 400 | Malformed body, or a path outside the work dir. 415: the wrong `Content-Type`. 413: a body over the cap |
| `unauthorized` | 401 | Missing or wrong token. 403: the request carries an `Origin` header (a browser) |
| `unreachable` | — | Client-side: no reply (agent down, or the context was cancelled; the cause unwraps). After a download, the outcome is **unknown**, so compare before retrying |
| `not_found` | 404 | No such session or file |
| `busy` | 409 | Another session is open or still closing (one project at a time: `data.openSession` names it), the session has a call in flight, or the CPU belongs to another session's project |
| `gate` | 412 | A probe gate failed (TIA, group, licence). The message names it. Once TIA Portal has died the `tia` gate fails for good: restart the agent |
| `target_refused` | 403 | The CPU address is not in `TIAD_TARGETS` |
| `decision_required` | 409 | A download question has no answer in the request. `data.questions` lists them |
| `declined` | 409 | A download question was answered no. `data.questions` lists them, and nothing is loaded |
| `compile_failed` | 422 | Compile errors. `data` is the compile result |
| `not_compiled` | 409 | A download of a project not fully compiled since its last change. Nothing reached TIA |
| `operation_failed` | 500 | Openness threw (the message carries its text), or a device pin file is unreadable (§3.8) |
| `device_changed` | 409 | The CPU's identity differs from its device pin (§3.8). The message names both; nothing was loaded and the pin stands |
| `device_unverified` | 409 | The CPU has a device pin, but its identity could not be read, so the pin could not be checked, and the request carries no device attestation that can stand in for it (§3.8). The message names the attestation |
| `certificate_not_compared` | 409 | The request pinned a CPU certificate (`trustCertificate`) that was compared with nothing: TIA asked no certificate question, no earlier operation compared it, and the TIA project does not hold it (§3.5, #2218). A download refused with it loaded nothing. The message names the certificate the project holds |
| `cpu_mismatch` | 409 | An apply's spec does not name the project's CPU (name, order, firmware), or a device of the spec's shares a name or an address with one the project keeps (§3.3). `data.cpu` is the project's CPU; nothing was changed. A deploy verify whose archived project's CPU is not at the record's address (§3.5, "Verifying a deploy"): `data.recordAddress`, `data.projectAddress`; nothing went online |
| `unclean_session` | 409 | An apply or an upload failed part-way on this session, so its project matches no spec: a later apply or save refuses. Close the session without saving (§3.3). Also every save, deploy archive (so every download) and import after a software import changed blocks outside its group (§3.4) |
| `foreign_block` | 409 | A software import's sources declare a program block that exists outside the import's group, which TIA would replace (§3.4). The message names each block, its number and its group. Nothing was imported |
| `outcome_unknown` | 500 | A download may have loaded the CPU, or not: TIA failed once it asked a check, tiad cancelled after an answer that can change the CPU (`data.actingAnswers` names them), the compare right after a load failed or differs, or TIA's side broke its contract. Not fatal: compare on the same session before anything else. The exception: when TIA Portal itself died in the download, it is fatal and names the fix (restart the agent, then compare in a fresh session), since every project open on that TIA is gone. The client's `OutcomeUnknown` covers this and `unreachable` |

### 3.3 The station spec

This is the JSON form of `target.siemens` minus the agent fields.
Passwords are never in the spec or the repo: the caller sends them from its
own environment in `secrets` (§3.4).

```json
{
  "cpu": {
    "name": "PLC_1", "order": "6ES7 510-1DK03-0AB0", "firmware": "V3.1",
    "address": "192.0.2.10", "subnetMask": "255.255.255.0", "router": "",
    "profinetName": "plc_1", "configurationProtection": "password"
  },
  "webServer": { "enabled": true, "users": [ { "name": "naut", "rights": ["read", "write", "mode"] } ] },
  "modules": [ { "slot": 2, "order": "6ES7 131-6BH01-0BA0", "firmware": "V2.0", "inputStart": 0 } ],
  "profinet": {
    "updateTime": "16ms",
    "devices": [ {
      "gsdml": "GSDML-V2.4-Vendor-Device-20261117.xml",
      "dap": "DAP_1",
      "name": "io-device-1", "address": "192.0.2.20",
      "updateTime": "16ms",
      "modules": [ { "slot": 1, "subslot": 1, "module": "ID_Mod_In4Out2", "inputStart": 100, "outputStart": 100 } ]
    } ]
  }
}
```

The rules for applying a spec:

- **Device names are always explicit.** Automatic name generation is off.
  Names follow the PROFINET rules:
  - lowercase DNS-style labels;
  - at most 240 characters;
  - no n.n.n.n form (n = 0-999);
  - no first label of the form `port-xyz` or `port-xyz-abcde`.
- **Slot 1 is the CPU's own.** Local modules go in slot 2 and up
  *(verify on the S2a upload)*.
- **The update time is at least 16 ms.** For a nautilus device (a
  `profinet-manifest:` reference) it is also one its GSDML offers:
  RT_CLASS_1 at a 1 ms send clock, reduction ratio 1 … 512, so 16, 32,
  64, 128, 256 or 512 ms and not below the device's `min-cycle`. A
  reference with no update time gets the first of those at or above
  `min-cycle`, set explicitly (#898).
- **Modules are found by their GSDML module ID.** I/O starts are optional,
  and TIA assigns any that are left out.
- **Applying a spec makes the project match it.** A device or module that
  is not in the spec is removed. That is how naut-profinet's
  module-difference test removes a module. The exception, until tiad
  configures IO devices: an apply that keeps the project's CPU keeps the
  devices besides its station as found, and lists them ("Which CPU an
  apply uses" below).
- **Every device's GSDML must already be installed** (`gsd/install`).
- **Every web user needs a password** in `secrets.webUsers` when the server
  is on. It meets TIA's password rules and then the project's own policy
  for local users, and it is its own secret: never the protection,
  configuration or Full access password, never another web user's. Its
  rights are any of `read`, `write`, `mode` (change RUN/STOP) and
  `diagnostics`. A name is 1 to 32 letters, digits, `_`, `-` and `.`,
  starting with a letter; `nautilus` and `Anonymous` are reserved in any
  case, and names are compared ignoring case. `webServer.users` with
  `enabled: false` is refused: a server that is off has no users.
- **The web server comes on only over access control on** (#789 stage 5
  (A) step 2). With access control off, a FW 3.1 CPU's web server knows
  one user, "Anonymous", with full rights over the CPU (S7-1500 Web server
  manual, 11/2023): anyone who reaches it could write tags and stop the
  CPU.
  - `webServer.enabled: true` sets the CPU's `WebserverActivate`, then
    `WebserverHttpsOnly` (every such CPU has a user with a password, so
    never plain HTTP), then `UseWebServerForInterface` on the PROFINET
    interface that carries the CPU's address (a device item attribute, not
    the node's), writing only what differs, and reads all three back.
  - It needs the CPU's access control to read exactly
    `EnabledWithAccessControl`. `Disabled`, a CPU without the setting and
    any other state refuse, naming the fix. One rule, checked twice:
    before any write for a kept CPU (beside the `cpu.accessControl`
    check), and in the station step after access control is applied,
    before the server is switched on, for any CPU.
  - `enabled: false` turns both off. It is never refused.
  - `webServer` left out keeps a kept CPU's web server as found and turns
    a new CPU's off. An adopted CPU with access control off is applied
    without `webServer`. As found is never silent: a kept CPU whose server
    is on over access control off gets a WARNING note (and log line)
    naming `enabled: false` as the fix, since a download would load it.
  - **Web users** (step 2B). Each is a local user of the project with
    its password from `secrets.webUsers` and tiad's password record in its
    comment (as `nautilus`), holding one role, `nautilus web <name>`,
    which tiad makes and marks by its comment. That role holds exactly
    the user's rights on the CPU: `read` = `WebReadTags`, `write` =
    `WebWriteTags`, `mode` = `WebChangeOperatingMode`, `diagnostics` =
    `WebAllowDiagnostics`. Nothing is implied (`write` does not give
    `read`; a user with `write` or `mode` and no `read` gets a note).
    Exact means: missing rights granted, any other right revoked (Full
    access too), the user holds that role alone (system roles too), no
    other user holds it, the user is active; all read back. Every right is
    resolved against what the CPU offers before the first user or role is
    written.
  - Refused before any write: a user or role of that name tiad did not
    make (never taken over, no record-only route), and an active
    anonymous user (Openness `UmacConfigurator.AnonymousUser`; anyone who
    reaches the server would get its roles' rights) while the server is
    to be on. tiad never activates or deactivates the anonymous user.
  - A found web user's password is settled before the station step, as
    the Full access user's: unchanged when the record matches, else the
    record first, then the password, the record put back when TIA refuses
    it. A refusal after an earlier user's password was set leaves that one
    set (its record matches it) and the session uncompiled.
    Web users have no record-only route: under another agent key's record
    (the agent's key lost), an unchanged web password is refused as one
    the user had, so it must change: the refusal says so and names
    `secrets.webUsers[<name>]`. Rotating a web password is cheap and
    fails closed.
  - The limit of "exact": tiad sees a user's roles through Openness's
    `ProjectUser.Roles` and the project's local users. A role reaching a
    web user through a user group, a UMC user or group holding a tiad web
    role, and the role's rights on other devices or its engineering
    rights are not checked; each needs someone to edit a tiad-marked user
    or role in TIA by hand.
  - Stale web users: a role tiad marked for a user no longer in
    `webServer.users` is deleted, and so is that user when it carries a
    tiad record. Only the role's marker finds them, so `nautilus` and
    users or roles tiad did not make are never removed. `enabled: false`
    removes them all; `webServer` left out keeps them on a kept CPU and
    removes them on a new one (whose server goes off). An upload removes
    the web users and roles its session made, as it does `nautilus`.
  - Left out on a kept CPU whose server is on over access control on,
    two more WARNING notes: plain HTTP allowed (web passwords in clear),
    and an active anonymous user. A read that fails is logged and said,
    never failing the apply.
  - The agent logs every runtime right the CPU offers, the project's
    users with their roles and the anonymous user's state, once a run.
  - `syslog` (`WebReadSyslog`) lets a web user read the CPU's security
    log over the Web API. No other right implies it, and nothing grants
    it unless the spec lists it.
  - Proven offline on the TIA machine (2026-11-22, through the agent, no
    CPU contact): a new 1510SP FW 3.1 station with `fullAccessUser`, the
    server on and two web users (`read`; all four rights) compiles with 0
    errors and 0 warnings. Applying it again leaves both passwords
    unchanged; a rotated password is set; a dropped user goes with its
    role; a 32-character name is taken; `enabled: false` removes the last
    one and compiles. A new project has no anonymous user (Openness reads
    `AnonymousUser` as none). A compile after a users-only change
    reported the hardware "up-to-date" and compiled the PKI container.
  - Compiled offline, not proven on a CPU: that these rights let a web
    user log on to the Web API and read, write, change the mode and read
    the diagnostic buffer, and that a download after a users-only change
    carries the new users (the first access-control bench window).
  - Proven offline on the TIA machine (2026-11-22, through the agent, no
    CPU contact): a new 1510SP FW 3.1 station with `fullAccessUser` and
    the server on compiles with 0 errors and 0 warnings, and so do off and
    on again. Only once the server is on does TIA offer
    `WebserverHttpsOnly`, `WebserverCertificate`,
    `WebserverDataAccessViaWebApiOnly` and the other `Webserver*`
    attributes. The CPU's web runtime rights include `WebReadTags`,
    `WebWriteTags`, `WebChangeOperatingMode`, `WebAllowDiagnostics`,
    `WebReadSyslog` and `WebDownloadServiceData` (step 2B maps the spec's
    rights onto them). A new project's users hold only `nautilus`: no
    "Anonymous" appears among the project users. A second run proved
    the final shape: a create without `webServer` writes nothing and
    reads back off; on (with HTTPS only), off and on again each read back
    and compile with 0 errors.
  - Unproven: whether a kept project can give "Anonymous" a role (it is
    not among Openness's project users, but `UmacConfigurator` offers it
    as `AnonymousUser`); that a hardware download of a
    station with the server on serves the Web API (the first
    access-control bench window).
- **`cpu.configurationProtection` is required on the wire**: the FW 3.1
  protection of the CPU's confidential configuration data (#789, decision
  of 2026-11-19). A FW 3.1 CPU does not compile until it is set up.
  Setting it up is not enough on its own: a new FW 3.1 CPU also needs a
  user with the runtime right Full access ("Users and roles"), which
  `cpu.accessControl` gives it (below).
  - `password`: protected, with `secrets.configurationPassword`. A CPU
    already protected is left as it is: TIA cannot check a password
    offline, and a download asks for it. The apply's `notes` say so,
    because a changed secret does not reach the project: to change the
    password, apply `none` with the old one, then `password` with the new.
  - `none`: off, an explicit choice. Turning off a protected CPU needs its
    password. A CPU never set up is turned off by `Protect` with a
    throwaway password (16 random bytes, never logged or kept) and
    `Unprotect` with it, two proven steps. If anything fails after that
    `Protect`, tiad removes the CPU from the project, so no CPU is left
    protected by a password nobody holds, and the error says to close the
    session without saving (the apply failed part-way, see "Which CPU an
    apply uses").
  - `keep`: tiad changes nothing, for an adopted station. A CPU whose
    protection is not set up (TIA's default for a new CPU) refuses `keep`,
    because it would not compile.
  - The decision comes from the state the project holds after the
    station step, not from the spec applied before. After every write
    tiad reads the state back and refuses unless it is the promised one.
    A CPU without the setting (firmware before 3.1) takes only `keep`.
  - After an upload, a spec that names the uploaded CPU keeps it and its
    setting, so `keep` keeps what the CPU was found with.
  - In `nautilus.yaml` the field is `configuration-protection`. Left out,
    it is `password`: a new station is protected by default.
  - Proven offline on the TIA machine (2026-11-20, through the agent): a
    new CPU reads `WithoutPassword`; `Protect` moves it, or a CPU at
    `None`, to `WithPassword`; `Unprotect` with the password moves it to
    `None`; `none` on a new CPU ends at `None`. The read-back still
    refuses any state TIA did not promise.
    `Unprotect` with a wrong password is refused by TIA ("the provided
    PLC Master secret is not matching", proven 2026-11-20), and the
    protection stays on.
- **`cpu.accessControl` is required on the wire**: the CPU's PLC access
  control, users and roles (#789, decision of 2026-11-20). A new FW 3.1
  CPU has access control on (TIA's default, `EnabledWithAccessControl`)
  and does not compile until a user holds the runtime right Full access
  ("Users and roles: At least one user must have the following runtime
  right: Full access").
  - `fullAccessUser`: access control on, with one local user,
    `nautilus`, in one custom role, `nautilus full access`, which holds
    the CPU's runtime right Full access. The user's password is
    `secrets.fullAccessPassword`, its own secret, never the protection or
    configuration password.
    - On a CPU the apply makes, tiad sets access control on (TIA's
      default already is) and reads it back.
    - On a CPU the apply keeps, access control must already be on: tiad
      never turns it on for a CPU it did not make unasked. Anything else
      (`Disabled`, as the S2a upload found the bench CPU, the legacy
      access levels, a CPU without the setting) refuses before any write,
      naming `keep`.
    - **Turning it on for a kept CPU (`accessControlTurnOn`, K,
      naut-lead 2026-11-23).** Only a request flag on `PUT .../station`
      (naut: `--turn-on-access-control`), never the spec: `access-control`
      defaults to `full-access-user`, so an adopted project is never
      turned on by the default. It goes with `fullAccessUser` only, and
      turns on exactly `Disabled` (any other state still refuses). Before
      any write tiad reads the project's anonymous user and local users:
      an active anonymous user holding any runtime right beyond reading
      (the protection levels count as writing: HMI access lets an HMI
      write tags), a right tiad does not know, or a role whose rights it
      cannot read (a system role) refuses, since the CPU would look
      protected and not be; read rights only, or no role, give a warning
      note; the other local users are listed (they may log on once it is
      on). tiad turns it on, reads it back, and journals it. Until a
      download on the same session loads it, that session downloads only
      by a hardware load that resets user management with
      `attestation.cpuAccessControl` `"disabled"` (the attestation route;
      software only, `"enabled"`, no attestation and dry runs, which reach
      the CPU, are refused before anything reaches it), and
      `POST .../save` refuses. A turn-on after an upload on the same
      session re-arms a spent gate. tiad.Openness archives the saved
      project, so the deploy record's archive, made just before TIA's
      download, saves it in place: before that, tiad marks the project
      turn-on pending (a file `<project>.ap21.turn-on-pending` beside it,
      and `accessTurnOn` on the deploy's intent line), and removes the
      mark only on a verified load. Opening a marked project, or adopting
      the archive of a turn-on deploy whose record is not `loaded`,
      re-arms the gate (the open and the adopt say so in `notes`), which
      then also lets `"enabled"`: that download may have loaded it, and
      the logon route needs tiad logged on as `nautilus`. The file API
      neither writes nor deletes a mark; an apply that finds the
      project's access control off (the archive failed before it saved,
      or an upload brought the CPU's off state back) removes it. After the
      apply, tiad reads the anonymous user again with access control on
      (TIA may read a role's runtime rights only then); a refusal there
      leaves the session unclean. A project archive the operator brings
      (`--adopt FILE.zap21`) carries no mark. A loosening on the
      operator's word: tiad cannot read a CPU's access control online
      (#616 tighten-later).
    - The user and the role are found or made, by name. tiad takes over
      neither unasked: a found role must carry tiad's comment, and a
      found user tiad's record (below), or the apply refuses before any
      write, naming `keep`. A found user without a record can be taken
      over only explicitly, with `fullAccessRecordOnly` (journalled); a
      found role never is.
    - **tiad's record.** TIA refuses to set a password the user has had
      (its current one included, as many as the project's policy blocks
      for reuse, 5 by default), and cannot check one offline. So tiad
      keeps a record of the password it set in the user's comment in the
      project, never the password: `tiad password record
      v2:<key id>:<salt>:<HMAC-SHA256>` of the salt, the user and the
      password, under the agent's own random key (`TIAD_ACCESS_KEY_FILE`,
      made by the installer, locked like the token, kept across reinstalls
      and an uninstall; not the token). The salt is random per record, so
      one password gives a different record in every project, and the key
      id tells this agent's records from another key's.
    - **A found user's password, before any write.** The apply settles
      it first, so a refusal leaves the session as it was:
      - the record matches the secret: left ("unchanged" in `notes`);
      - otherwise tiad writes the new record, then sets the password
        ("now secrets.fullAccessPassword"), so a rotated secret reaches a
        reused project; if TIA refuses the password as one the user had,
        tiad puts the old record back and refuses: "choose another
        password". If putting it back fails, the session is unclean, and an
        upload (which replaces devices, not users) refuses too;
      - the record is another agent key's (a new machine, a lost key) and
        TIA refuses the unchanged secret: tiad cannot tell the current
        password from an older one, says so, and names
        `fullAccessRecordOnly`;
      - `fullAccessRecordOnly` (on `PUT .../station`, with
        `fullAccessUser`) records the secret as the user's password without
        setting it, journalled on the agent's log.
      Openness has no typed error for TIA's refusal, so the glue matches
      its one phrase ("The specified password has already been used") and
      nothing wider; any other failure stays TIA's own.
    - The record tells what tiad last set or recorded in this project, not
      what the user has now: a password changed in TIA by hand still reads
      "unchanged". Nor does it say anything about the CPU until a download
      loads the users (below).
    - After the writes tiad reads back that the user holds Full access
      through the role on this CPU, and refuses otherwise.
    - The password meets TIA's rules (below) before any TIA call; it is
      none of the other secrets (protection, configuration, a web user's);
      and it meets the project's own password policy for local users
      before any write of an apply (TIA's default: 10 characters, a
      digit, upper and lower case; a project may ask more; a special
      character is ASCII punctuation only, never looser than TIA). The
      policy is checked even when the password will not be set. On
      `POST /v1/projects` the new project's policy is read once it is
      made, so a refusal there has replaced the old project of that name,
      as any create does. The refusal names every rule and never the
      password.
  - `keep`: tiad changes nothing, for an adopted station. Unlike
    `configurationProtection`, a new CPU takes `keep` too; it then fails
    its hardware compile, which names the missing Full access user.
  - Users and roles belong to the project, not to the CPU: they outlive
    a device delete (proven for a CPU deleted in TIA; for an upload,
    modelled by the fakes, unproven live). An upload removes, before it
    uploads, exactly the user and role that applies on the same session
    made (taking the role off every user first), and reports what it
    removed in `removedAccess`, so a create, upload and apply on one
    session leave an adopted project with no user tiad made for the
    throwaway station. A project saved, reopened and uploaded keeps them,
    as does a user or role the project held before (one an earlier deploy
    made on purpose).
  - A plain local user does not protect the project: it still opens
    without a login (only a project administrator does that, which tiad
    never makes).
  - In `nautilus.yaml` the field is `access-control`: `full-access-user`
    (the default, left out) or `keep`. Turning a kept CPU's access
    control on is `naut siemens deploy --turn-on-access-control`, never a
    value here (above).
  - A download raises TIA's `UserManagementDownload` (keep the CPU's
    users, update them but keep its passwords, or load the project's).
    tiad answers it with keep (`user-management`,
    `userManagementKeepOnline`) only for a session whose specs have only
    ever kept access control: under `fullAccessUser`, or `keep` after
    `fullAccessUser` on the same session, it is refused. On a hardware
    load, where TIA refuses keep, it may answer reset to the project's
    (`userManagementResetToProject`) only in the cases §3.5 lists: to a
    project with access control off, or to the user `nautilus` this
    session set with the request's password; over a CPU whose access
    control is attested off, or one tiad has logged on to as `nautilus`
    in the same download. A new station's first live download (its users
    loaded over a CPU with access control off) goes that way; whether
    TIA takes it is for the first bench window to show. The rule is per session: a project an earlier
    session set to `fullAccessUser`, saved, then reopened and kept, counts
    as found like any adopted project (it still holds tiad's Full access
    user). Its first hardware download with `userManagementKeepOnline`
    is a watched bench step until TIA's handling of that is proven.
  - Proven offline on the TIA machine (2026-11-20, through the agent):
    a new station with `password` and `fullAccessUser` compiles with 0
    errors, applying it again finds the user and changes nothing, and the
    saved project reopens without a login; a new CPU with `keep` fails
    its compile on Full access; the S2a copy (`Disabled`) refuses
    `fullAccessUser` naming `keep`, and `keep` compiles; the user and role
    survive a CPU deleted in TIA, and an apply that makes the CPU anew
    finds them and grants Full access on it (0 errors); an upload's
    removal runs on TIA, the role taken off its users first; with the
    record: the same secret is left, a rotated one is set and is then
    unchanged, one the user had is refused before any write (the same
    session then applies and saves), and a reopened project's record
    still matches. TIA serves the runtime rights from the station,
    and Full access is the right `ProtectionLevelFullAccess`. Unproven:
    whether TIA refuses to make a user again, under a removed user's name,
    with a password that user had (an upload, then an apply; it needs a
    live upload); whether TIA deletes a role a user still holds without
    that (tiad never asks it to).
- **Which CPU an apply uses** (#789). The agent reads the project's CPU
  before it writes anything, and decides:
  - The project holds no CPU: the apply removes every device and makes
    the CPU from the spec.
  - The CPU device item's name, its order number and its firmware are the
    spec's: the apply keeps that CPU, with its program and its
    configuration protection, and sets the spec's CPU settings on it.
    Firmware compares exactly, a leading `V` aside: TIA stores the version
    the station was configured with, so `V3.1` is not `V3.1.3` (unlike the
    device pin, §3.8, there is no major.minor widening).
  - Anything else refuses with `cpu_mismatch`, naming what differs, with
    the project's CPU in `data.cpu`. tiad never replaces a project's CPU
    on an apply: to keep the CPU, apply a spec naming it (an upload
    returns the same `cpu`); for a new CPU, create the project again. This
    is a change from before #789's reuse, when an apply with another CPU
    deleted the station and made it anew without saying so.
  - The devices besides the CPU's station (an adopted station's PROFINET
    IO device, say), wherever the project holds them (its own, ungrouped,
    or in a user device group at any depth), are kept as found: tiad does
    not configure IO devices yet. The apply lists them in `keptDevices`
    and in a note. A download lists them again in its result (a dry run's
    too) and in the data of a `decision_required` or `declined` refusal,
    and journals them on its audit line (`kept=[...]`). Loading them is a
    download question of its own (`kept-devices`, §3.5): a real download
    needs `decisions.keptDevices` naming exactly them, and the audit line
    journals that answer too. A kept device that
    shares a name, a PROFINET name or an address with the spec refuses
    (`cpu_mismatch`) rather than coexist.
  - A refusal before any write leaves the session as it was: a mismatch,
    a kept-device collision, a part of the spec this agent cannot
    configure yet, and, when the CPU is reused, `keep` with nothing to
    keep or a missing password. When the apply makes the CPU, the
    protection is decided only once the new CPU exists, so such a
    refusal there comes after the write and leaves the session unclean.
  - A project with more than one CPU refuses: tiad handles one.
  - Each kept device is listed once per network node (every interface),
    so a collision on any of its addresses or PROFINET names is seen.
  - An apply or an upload that fails part-way leaves the session unclean:
    its project matches no spec, so a later apply or save refuses with
    `unclean_session`, and the session can only be closed without saving.
    A CPU left half-applied is never reused, even by saving and reopening
    the project. A successful upload replaces the project and cleans the
    session.
  - Proven offline on the TIA machine (2026-11-20, a copy of the S2a
    upload, through the agent): a wrong name and a `V3.1.3` firmware
    refuse with the project's CPU in `data.cpu`; the CPU named as the
    project holds it is taken over, its IO device kept and listed, and
    the hardware compiles with 0 errors; a created project's second apply
    of the same spec changes nothing.
- **A password that may be set meets TIA's rules before any TIA call**
  (`configurationProtection: password`, `accessControl: fullAccessUser`): 10 to 120 characters (UTF-16 code units), at least one
  digit, one upper-case and one lower-case letter (ASCII classes, which
  can only be stricter than TIA). The refusal names every rule broken and
  never the password. A password that only unlocks (`none`, a download)
  is never checked: it was set under whatever rules TIA had then.
- **I-device transfer areas come later**, as `iDevice:` (P6).

**Where a PROFINET device's entry comes from.** In `nautilus.yaml`, a
nautilus PROFINET device is a reference, not a copy:
`{profinet-manifest: <path>, address: <host address>, update-time: 16ms}`.
naut expands the reference into the explicit JSON above with the profinet
package's exported manifest parser (subslots, identity, generated GSDML).
That way the PLC's config and the device's own driver read one file. A copy
could drift, and drift is exactly the module difference the PROFINET tests
create on purpose. tiad itself only ever sees the explicit form.

### 3.4 Calls

Which calls start TIA: `health`, `probe` and the file calls never do,
so they cost no trial time on a fresh clone. Every other call starts the
headless TIA process if it is not already running.

Each gate is `ok`, `failed` or `unknown`. A failed gate, or a state the
agent or client does not know, stops every TIA call with `gate`. An
unknown gate is reported honestly but blocks nothing. The `licence` gate
is `unknown` ("not readable until TIA's first start"): no headless licence
query was found, and the trial is created at the first start. The TIA side
latches it `failed` when a TIA start reports a licence error and `ok` once
TIA starts licensed. S2a compares the licence manager's and ProgramData's
state across the first start, to find a read that works before it.

| Call | Body → data |
|---|---|
| `GET /v1/health` | → `{version, tia, openness, sessions, targets, ui, certificateCheck}`. `ui`: the agent runs TIA with its user interface (`TIAD_UI=1`). `certificateCheck`: the agent refuses a pin it compared with nothing (#2218); naut sends a pin to no other agent |
| `GET /v1/probe` | → `{usable, gates: [{name, ok, state, detail, remedy}]}`. Gates: `tia`, `openness-group`, `openness-allowlist`, `licence`, `workdir`. `usable`: no gate blocks. Always 200 |
| `PUT /v1/files/{path}` | raw bytes → `{path, size}` |
| `GET /v1/files/{path}` | → raw bytes. `GET /v1/files` lists the work dir: `{files: [{path, size}]}` |

Every path in a request obeys one sandbox rule (`tiad.CleanPath`):

- relative, with forward slashes;
- no `..`, no drive letter or other `:`;
- no control characters or `<>"|?*`;
- no segment ending in a dot or a space;
- no Windows device name (`CON`, `NUL`, `COM1`, …, with or without an
  extension).

The client checks each path and the agent checks again.
| `DELETE /v1/files/{path}` | → `{}` |
| `POST /v1/gsd/install` | `{path}` → `{path, alreadyInstalled}` (P1) |
| `POST /v1/projects` | `{name, station, secrets}` → `{session, project}`. A fresh project built from the spec |
| `POST /v1/projects/adopt` | `{name, archive? \| deploy?, replace?, address?}` → `{project, source: {archive? \| deploy?, sha256, bytes}, cpu, cpuAddress, keptDevices, address?}` (#1272). Makes a project archive the saved project of a deploy named `name`, `projects/<name>/<name>.ap21`: exactly one source, a `.zap21` in the work dir (`archive`) or a deploy record's archive (`deploy`, hashed against the record and refused when broken, when the record loaded nothing, or when the archived CPU is not at the record's address). A copy is retrieved in the agent's staging, saved there with TIA's `SaveAs` (which renames the project to `name`; measured on V21), read and closed: no session stays open. A project whose CPU tiad cannot read is refused; so is one whose CPU is not at `address` (`cpu_mismatch`), the deploy's CPU, so an archive of another CPU (or from before an address change) is never adopted for this one. A `projects/<name>/` that holds anything is refused unless `replace` (as a create replaces one; naut asks only for an adoption no download took), and is removed only once the new source is staged and hashed (audited); a source inside it is refused. A failed or refused adopt leaves no project behind. `cpuAddress` is where the adopted project has its CPU; `address` in the reply is the record's, for a deploy source |
| `POST /v1/sessions` | `{path}` (a project or archive in the work dir) → `{session, project}` |
| `GET /v1/sessions` | → `{sessions: [{session, project, idleSeconds}]}` |
| `DELETE /v1/sessions/{id}` | → `{}`. Closes without saving |
| `PUT /v1/sessions/{id}/station` | `{station, secrets}` → `{changes: [string], notes?: [string], keptDevices?: [{name, profinetName, address}]}` (P2, P5). Keeps the project's CPU or makes one (§3.3, "Which CPU an apply uses"). `notes` is what the caller should know besides the changes (a protected CPU kept its password, the Full access user made or found, devices kept as found). On the first apply to an opened or uploaded project, `changes` compares the spec with the project as found (`CpuReuse.Found`, #1272): each interface node value that differs (address, subnet mask, router, PROFINET name, a name TIA generated), the configuration protection step, and whether the access and web steps wrote anything (a user, role, right, password or web server switch); empty is "no change". A node the agent could not read counts as a change, never none |
| `POST /v1/sessions/{id}/software` | `{group, sources, tagTables, prune, prunePrefix (with prune), obs?: [{name, number, cycleMs}]}` → `{results: [{path, ok, messages}], blocks: [{name, kind}], obs?: [{name, action, was?, now?}], foreign: [{name, kind, number, group, dataType?}]}`. Generates blocks into the group named `group`, and a source of data types (`TYPE … END_TYPE` only) into the PLC data types' user group of the same name; `blocks` lists that group's blocks and data types (`UDT`). `foreign` lists every program block, then every data type (`dataType: true`, its group a path from the data types' root), outside the group after the import, by group path (`""`, the root, first) and then name: what a download loads besides nautilus's own, for the deploy plan (#1326). `kind` is OB, FB, FC, DB or UDT, or the block's Openness type name for one tiad has no kind for. An agent older than #1326 sends no `foreign`, which naut says in the plan rather than showing none `obs` are the cyclic interrupt OBs the agent makes first (see "Cyclic interrupt OBs" below). With `prune`, blocks and then data types in that group that no source produced are deleted. A prune needs `prunePrefix` (naut sends the block prefix): without one (empty, or only white space) the call is refused (400 `bad_request` naming the field, nothing imported, #1586), and with one it is refused first, naming each, when the group holds a block, cyclic interrupt OB or data type that no source declares and whose name lacks the prefix (a customer's object there). An agent older than D1b refuses `prunePrefix` as an unknown field, and naut says to reinstall it; a naut older than D1b, which prunes without it, gets the 400. An import never touches a block or data type outside the group: see "Blocks outside the group" below |
| `POST /v1/sessions/{id}/compile` | `{hardware, software}` → `{result: "success" or "warning" or "error", errors, warnings, messages: [{object, severity, text, path?}]}`. Each message is a leaf of TIA's message tree; `path` is its parents, outermost first. For an error in an SCL block, `object` is the line in the block's body (1 is the `BEGIN` line) and the block is the last parent: `{object: "4", path: ["PLC_1", "Program blocks", "nautilus", "naut_Main (FB1)"]}` (measured on TIA V21, #789) |
| `POST /v1/sessions/{id}/download` | §3.5 (P3) |
| `POST /v1/sessions/{id}/compare` | `{secrets?: {fullAccessPassword}, deviceAttestation?: {by, order, firmware}}` (§3.9, §3.8) → `{equal, differences: [{object, state}], blindTrust}`. An online compare. `blindTrust` is the TIA instance's (§3.8), or `null`. A project opened as found, with no spec applied yet (an adopted one), compares with its own CPU at the address the project holds; still only a target. `address` is the CPU compared with, which naut checks is the deploy's |
| `POST /v1/sessions/{id}/fingerprint` | `{trustUnverifiedCertificate?, secrets?: {fullAccessPassword}, deviceAttestation?}` → `{address, items: [{identifier, value}], trustedBlindly, blindTrust}`. TIA's fingerprint of the session's CPU, read online and read-only (§3.8). It never logs on: `secrets` are accepted and not used, and a CPU with access control on is refused `409 fingerprint_unavailable`, naming verify (#1336) |
| `POST /v1/sessions/{id}/export` | `{dir, blocks: "scl" or "xml" or "", tagTables, hardware, gsdml}` → `{files: [path]}` (P6 for `gsdml`) |
| `POST /v1/sessions/{id}/upload` | `{trustUnverifiedCertificate?, trustCertificate?, secrets?: {fullAccessPassword}}` → `{trustedBlindly, blindTrust, device, pin, certificateCheck?, cpu: {name, order, firmware}, removedAccess?: [string]}`. `trustCertificate` pins the CPU's certificate, compared before the upload (§3.5); it excludes `trustUnverifiedCertificate`, and such an upload makes no device pin (`pin: "none"`). CPU into the session's project, for bringing a legacy CPU's program into nautilus (S2a: works). Pins the CPU's identity on first use, or checks it (§3.8). `cpu` is what a spec must name to keep the uploaded CPU. `removedAccess` names the user and role this session had made, removed first (§3.3, `cpu.accessControl`) |
| `POST /v1/sessions/{id}/save` | `{archive?}` → `{path}`. Refused (`unclean_session`) after an apply or upload failed part-way |
| `POST /v1/sessions/{id}/online` | `{online, secrets?: {fullAccessPassword}, deviceAttestation?, trustCertificate?}` → `{online, address, state?, certificateCheck?}`. Holds the session's project online to its CPU (`OnlineProvider.GoOnline`) and keeps it online, so TIA's window shows the CPU's state and its own online/offline compare; `{online: false}` takes it offline (`address` is then the CPU it was held to, `""` if none). Refused (`bad_request`) unless the agent runs with `TIAD_UI=1`. The CPU is the spec's (or, for a project opened as found, the project's own), a target, pin checked; TIA's questions are answered as a compare's (§3.9), with no blind trust; `trustCertificate` pins the CPU's certificate for the go-online TLS question as a verify's does (#2177): exactly that SHA-256 is trusted, another kept trust in the TIA instance refuses before going online (also on a session held online already, where TIA asks nothing); a pin compared with nothing is `certificate_not_compared` (§3.5, #2218), after which a new go-online is taken offline again and one held already stays online, a trust TIA gave is recorded even when going online then fails, and no pin trusts none. It loads, compares and writes nothing. While held online, compare, fingerprint and upload on the session are `busy`; a close goes offline first, and an offline step that fails keeps the project held (the close fails and keeps the session, to be closed again), so no close drops a live connection unasked. tiad's question handler stays attached while held, so a question TIA asks then (say, from something a person starts in the window) gets tiad's answer, never a dialog. A second `{online: true}` to the same CPU changes nothing |
| `POST /v1/sessions/{id}/show` | `{block}` → `{block, type, number, group}`. Opens the program block named `block` (compared without case) in TIA Portal's editor, with Openness's `ShowInEditor`. Refused (`bad_request`) unless the agent runs with `TIAD_UI=1`, before TIA is asked anything; a block the project lacks is `not_found`. It changes nothing in the project. `group` is the block's group path (`""` for the root) |
| `GET /v1/pins`, `POST /v1/pins/{address}` | The device pins (§3.8). An upload pins the CPU on first use and must match after; every other online call (verify, compare, download, online, fingerprint) checks the pin first, on the operator's `deviceAttestation` while tiad cannot read a CPU's identity online |
| `GET /v1/deploys[?address=]` | → `{deploys: [{id, at, session, project, address, hardware, software, source, outsideChanges?, tia, archive, attestation, deviceAttestation, keptDevices, blindTrust, outcome, status}], unreadableLines}`. The deploy record, newest first (§3.5, "The deploy record"). Never starts TIA |
| `POST /v1/deploys/verify` | `{deploy, fingerprint?: {trustUnverifiedCertificate?}, secrets?: {fullAccessPassword}, deviceAttestation?}` → `{deploy, address, status, latest, unreadableLines, verdict, broken?, session?, differences?, blocks?, blindTrust?, changedOutside, fingerprint?, fingerprintError?, fingerprintUnavailable?, closeError?}` (a `broken` verdict has no session, differences, blocks or blind trust). Whether the CPU still runs a deploy: its archive opened in a session of its own and compared online (§3.5, "Verifying a deploy"). `verdict` is `equal`, `different` or `broken` |

**Blocks outside the group (#789).** TIA's generate-from-source does not
stop at the group it is given. On the TIA VM a source declaring
`FUNCTION_BLOCK "Main"` silently replaced the project's own `Main` [OB1],
outside the group, with an FB. On an adopted project that is the
customer's program gone, and §2a promises everything outside the owned
blocks is carried through untouched. So:

- Before anything is imported, tiad reads the block every source header
  declares (`ORGANIZATION_BLOCK`, `FUNCTION_BLOCK`, `FUNCTION`,
  `DATA_BLOCK`; any case, quoted or bare, after comments). A name that
  matches a program block outside the group, in TIA's case-insensitive
  names, refuses the whole call with `foreign_block`, before anything is
  imported. The fix is a name the project does not use: the writer's
  block prefix.
- After the import, tiad compares every block outside the group with the
  blocks before it. Any change (a block gone, or there with another kind,
  number or group, or a new one) fails the call with `operation_failed`
  naming it. That session is then never saved, archived for a deploy (so
  never downloaded) or imported into again (`unclean_session`); it can
  only be closed without saving.
- Data types (D1b, #1301, measured on the TIA VM 2026-11-24). TIA V21's
  `GenerateBlocksFromSource(PlcTypeUserGroup, …)` generates a `TYPE`
  source straight into a PLC data types user group, so a source of data
  types goes into the data types' group named like the block group (a
  source declaring a data type and a block is refused: each goes to its
  own group). Regenerating a type there replaces it in place; the
  compile then recompiles what uses it and moves their modified dates.
  TIA keeps one name for blocks and data types ("Type conflict: Object …
  cannot be overwritten"), and a type generated for the group while a
  same-named type sat in another user group came back where it sat, with
  no error. So the checks read blocks and data types as one list: a
  declared block or data type that names either outside the group (the
  root or any user group however deep, any case) refuses the call
  before anything is imported; the after-import check covers data types
  outside the group too (gone, moved, modified, new); and the glue fails
  the import when TIA hands back any object that is not a block in the
  block group or a data type in the data types' group, which leaves the
  session unusable whatever a check after it shows (the regenerated
  type may have kept its content and date).
- After an import, a compile on the session checks every block and data
  type outside the group the same way: TIA's date bump on nautilus's own
  objects is accepted, while a customer's object whose date moves (it
  uses something the import changed, such as one of nautilus's types)
  makes the session unusable, naming it (`unclean_session`), a
  fail-closed rule (D1b). Closing without saving recovers the session,
  not the deploy: while the project's own objects use nautilus's blocks
  or data types (or the project was not compiled as found), every deploy
  is refused the same way, and that needs the project changed outside
  nautilus (#616 lists it as a rule to loosen narrowly if a site needs
  it). Proven on the TIA VM: an adopted copy of the bench's as-found
  archive never trips it.
- The import group, the compile check after it and the by-name data
  type check in compares are per session: the session records the group
  of its import, and a deploy's record keeps it for a verify. A session
  that only opens a saved project imports nothing and checks neither;
  naut's deploy always imports first.
- A prune without `prunePrefix` is refused before anything is imported
  (#1586): it would delete every block in the group that no source
  declares, a customer's included. With it, prune deletes the group's
  blocks and data types that no source declares, all of them carrying
  the prefix.

**Cyclic interrupt OBs (#789).** A nautilus task runs in a cyclic
interrupt OB at the task's cycle, and SCL source cannot make one. Proven on
the VM:
- An `ORGANIZATION_BLOCK` source with no OB of its name becomes a program
  cycle OB numbered from 123.
- Openness has no `CreateOB`, and an OB's class (`SecondaryType`) is
  read-only.
- A SimaticML import of an empty LAD OB (`CyclicInterrupt`, its number,
  `CyclicTime` in µs) lands as asked. An empty SCL one is refused, since SCL
  needs a compile unit.
- An SCL source of the same name then replaces the body and keeps the
  class, number and cycle, again on a second load.
- `CyclicTime` cannot be written afterwards.

So `/software` takes `obs: [{name, number, cycleMs}]` (the writer's
`Output.OBs`), and before the sources the agent:
- keeps an OB of the group that is already as asked;
- creates a missing one by that import;
- recreates one with another cycle, number or class (deletes it and
  imports it again);
- with `prune`, removes another OB of the group that holds the number.

The reply's `obs` lists each step (`created`, `kept`, `recreated` with
`was` and `now`, `removed`). A deploy shows them before it asks to
download, so a cycle change is seen before it is confirmed.

Refused before anything is imported:
- a number outside 30-38 and 123-32767, or a cycle outside 1 ms-60 s;
- an `ORGANIZATION_BLOCK` source with no entry (it would silently be a
  program cycle OB), and an entry no source declares;
- a number held by a block outside the group (`foreign_block`), or by an
  OB of the group without `prune`;
- a block named `OB_<x>` while an OB `x` exists or is asked for. TIA
  keeps a system constant `OB_<name>` for every OB (`OB_Main` for Main),
  block names are case-insensitive, and TIA refuses the clash with `Type
  conflict: Object "OB_x" cannot be overwritten`. The VM's first golden
  run hit this (the writer's `OB_main` against Main), not an OB number,
  as an earlier note here guessed.

After the import each asked OB must be a cyclic interrupt OB in the group
with its number and cycle. Anything else fails the call and leaves the
session unusable, as a change outside the group does.

`secrets` is `{"webUsers": {"naut": "<password>"}, "protection": "<password>", "configurationPassword": "<password>", "fullAccessPassword": "<password>"}`.
Each password answers only its own question: the protection password
never answers `configuration-password`, and the other way round. The Full
access user's password answers no download question: it answers only TIA's
credentials question going online (§3.9), and it is the only secret
compare, fingerprint, upload and verify take.
tiad never logs it and never writes it to the work dir. Run tiad on
loopback or across the tailnet, because the requests are plain HTTP.

### 3.5 Download: every decision explicit

Request:

```json
{
  "address": "192.0.2.10",
  "hardware": true, "software": true,
  "dryRun": false,
  "decisions": { "stopCpu": true, "resetData": true, "overwrite": true,
                 "consistentDownload": true, "alarmTexts": true, "allBlocks": true,
                 "identificationDataLoadNothing": true,
                 "startAfter": true, "trustCertificate": "<sha256 fingerprint>",
                 "keptDevices": ["<device name>"], "acceptUnverifiedHardware": true,
                 "acceptBlindTrust": true },
  "announced": true,
  "attestation": { "by": "<who>", "text": "<the CPU's hardware configuration is what I intend to load>" },
  "secrets": { "protection": "<password>", "configurationPassword": "<password>" },
  "source": { "commit": "<git commit id>", "hash": "sha256:<hash of the sources sent>" },
  "outsideChanges": { "by": "<who>", "verdict": "different", "deploy": "<the verified deploy's id>" },
  "fingerprint": { "trustUnverifiedCertificate": true },
  "deviceAttestation": { "by": "<who>", "order": "<order number off the CPU>", "firmware": "<firmware off the CPU>" },
  "layoutDigest": "<the digest POST /v1/sessions/{id}/layout returned>"
}
```

Response: `{dryRun, downloaded, questions: [{id, message, detail, objects}], state, stateSource, keptDevices, blindTrust}`,
and on a download that loaded hardware `hardwareVerified: false`, a
`warning` and the `attestation` as journalled (`{by, at, text,
cpuAccessControl}`); on a download that reset the CPU's user management,
`userManagementReset`, the route that let it (`upload`, `attestation`,
`logon` or `instance-logon`).
The example leaves `user-management` out: a software load answers it
with `userManagementKeepOnline: true`, while a hardware load, where TIA
refuses keep, needs `userManagementResetToProject` under its rule
(`user-management`, below).

**What a download verifies, and what it does not.** A download verifies
the PLC software: it succeeds only when an online compare right after it
is equal, with every block the project holds seen identical (below). It
does **not** verify the hardware configuration, module parameters
included. Openness V21 has no online hardware compare, and every way
round it failed on the bench (#789: `HardwareObject.CompareTo` compares
only offline objects, the CPU compares different against any copy of
itself, and uploading the CPU next to the project's station fails or
crashes TIA). So a download that loads hardware (`hardware: true`) is
refused, before anything reaches the CPU, unless the request carries
both:
- `decisions.acceptUnverifiedHardware: true`, the opt-in, and
- `attestation`: the operator's statement that the CPU's hardware
  configuration is what they intend to load, `by` who (at most 200
  bytes) and `text` (at most 2000 bytes), neither blank. One over a
  limit is a `bad_request`, journalled by its size only. It may also
  say the CPU's access control as it is now, `cpuAccessControl`:
  `disabled` or `enabled` (any other word is a `bad_request`, journalled
  as `invalid`); a user-management reset rests on `disabled`, or on
  `enabled` together with tiad's logon (`user-management`, below). It
  must be the operator's own observation of the CPU, never a value a
  client fills in by default.

This holds on every CPU, the bench included: tiad cannot tell a bench
CPU from a customer's, so it never tries. Without the opt-in the
refusal is `decision_required` for the agent's own question
`unverified-hardware`, naming the fix; `acceptUnverifiedHardware: false`
is `declined` (download the software only). `by` is the caller's claim,
since tiad knows only a bearer token: a naut client fills it from the
principal it authenticated. `at` is tiad's own UTC clock when it
accepted the download, never the request's. The audit line journals
the attestation (`attestation={by=... at=... text=... cpuAccessControl=...}`,
`by` and `text` quoted) on every
outcome, refusals and `outcome_unknown` included; a successful download
echoes it for the caller's deploy record (§7). A client shows
`hardwareVerified: false` as a warning, never as a silent success. A
later check of modules and their parameters through the CPU's Web API
(§4) may sit beside the attestation; it would not replace it.

**`state` is TIA's word, not a read of the CPU** (#789). Openness has no
read of the CPU's operating mode, so `state` (`RUN` or `STOP`) comes
from TIA's own download messages, one per step ("PLC_1 stopped.",
"'Main' was loaded successfully.", "PLC_1 started." on the bench): the
last message that is exactly "<cpu> started." or "<cpu> stopped." for
the CPU loaded decides. `stateSource: "tia-message"` labels it as that
evidence. No such message means no `state`: a download that never
stopped the CPU (TIA says nothing of its mode then), or TIA in a language
other than English. A download that loaded and then ends in doubt (the
compare after it fails or differs) carries the same `state` and
`stateSource` in its `outcome_unknown` data (Go: `tiad.StateOf`). A
proof of the mode is the Web API's `Plc.ReadOperatingMode` (§4),
separate from the download.

**The dry run is provisional.** Openness is believed to answer TIA's
pre-download checks through a callback inside the real download call,
not in a separate pass *(verify in S2)*. If so, tiad's dry run is a
download whose callback records every check and then cancels it, and S2
must show that a cancelled download loads nothing. Until S2, the dry run
and the question IDs are the contract tiad aims for, not a measured
behaviour. So, until then:

- **A dry run must be announced too** (`announced: true`): it reaches
  the CPU.
- **Its response says `provisional: true`.**
- **TIA asks its checks one at a time, and lists them nowhere** (#789
  S2b, measured on the bench CPU and by reflecting over Openness V21
  offline): the pre-download callback gets one configuration per call,
  that configuration has no parent, and no Openness type holds the pending
  ones; Siemens documents only "called for each configuration that
  requires an action". So each check is answered on its own, only from
  the request, as TIA asks it, and the first one the request does not
  answer yes cancels the download there. TIA's side applies the answers as
  given; it never derives one itself.
- **Answers that can change the CPU are acting** (`stop-cpu`,
  `start-after` answered yes, `overwrite`, `consistent-download`,
  `alarm-texts`, `all-blocks`, `reinitialize`, and any check
  tiad does not know; a password, a certificate, `user-management`,
  `identification-data` or a start-after answered no is not). TIA may act on an answer
  before it asks the next check (Siemens's own sample says StopModules'
  StopAll "will set PLC into Stop mode"), so a cancel after an acting
  answer is never a clean refusal: it answers `outcome_unknown`, lists the
  acting answers in `data.actingAnswers`, and says plainly what they may
  have done ("TIA may already have stopped the CPU: check its mode and
  start it"). The audit line lists them too. Answer every check you are
  prepared to answer in the first request: a later cancel after a stop
  can leave the CPU in STOP. Whether TIA acts between checks is the
  question for the next bench window that walks past the first check.
- **A real download succeeds only on evidence** (#789): TIA's result
  says it loaded (`Success`, `Information` or `Warning`; TIA's messages
  come back in `messages`), AND an online compare of the PLC software
  right after, in the same call, is equal (`compareEqual: true`).
  Anything less is `outcome_unknown`, naming the part that failed: TIA's
  result (an `Error` state is never loaded, asked or not), the compare
  failing, or the compare differing (with the differing objects). This
  holds whether TIA asked no check or many. It fails closed, by design,
  where the compare cannot be equal: a CPU whose online access asks for
  credentials the request does not carry, or refuses them (§3.9: the
  compare fails), a hardware-only
  download onto software that already differs, a kept device or system
  block that compares different. Equal is the agent's call on TIA's
  compare tree, never TIA's tree alone: its root says identical, at
  least one object below the root was compared and found identical, no
  element anywhere is in a non-identical state, and every user program
  block the project holds (read in the same call, in its block group and
  every user group) is in
  the tree, wherever it sits, as an identical element of its label
  (`Main [OB1]`: name, kind, number). An empty tree, a tree of empty
  folders, a folder that says its contents differ without showing a
  differing child, or a tree that leaves out a block of the project is
  not equal and names why (`nothing compared`, `not compared`,
  `contents differ`, `<block> [FB1] not compared`); so is a block tiad
  cannot label, and a project with no blocks, or whose blocks were not
  read. So a download's success proves every block it sent landed, by
  name: the response's `blocks` (and `/compare`'s) and the audit line
  list them, so a caller checks the blocks it sent are among them.
  The data types of the session's import group (D1b) are required by
  name the same way, as an identical element labelled with the bare type
  name; the deploy record keeps the group, so a verify of the deploy
  requires them too. That label is unmeasured (no loaded type has been
  compared yet): a wrong guess can only refuse, since a type the CPU lacks
  shows in a non-identical state and one the tree leaves out is not
  compared. A session with no import group (a fingerprint read, a bare
  compare, a verify of an older deploy) requires none, as before.
  System blocks, software units, other data types and tag tables are not
  required by name, only never different; and a tag table named exactly
  like a block the tree leaves out would stand in for it (no object
  tiad makes is so named).
  The shape was pinned from the real tree an equal bench CPU reported
  (#789 dry-run window); the label of an FB, FC or DB is the same shape
  by reasoning, until a bench compare shows one. When the request said start
  the CPU and the download ends in doubt after TIA's call,
  `actingAnswers` names `start-after` too: TIA may have started it after
  loading.
  **The hardware configuration is never verified here**: Openness V21
  has no online hardware compare (`HardwareObject.CompareTo` compares two
  offline objects; the only online compare is
  `PlcSoftware.CompareToOnline`). So a download that loaded hardware
  says `hardwareVerified: false` and a `warning` in words, the audit line
  says `hardwareVerified=false`, and a client shows it as a warning, never
  a silent success. No hardware check stands in for it: the opt-in and
  the operator's attestation do ("What a download verifies, and what it
  does not", above; #789 revised gate).
- **Anything that leaves the CPU in doubt answers `outcome_unknown`**:
  TIA failing once it asked a check (a cancel included, since "a cancel
  loads nothing" is what S2 must prove), a cancel after an acting answer,
  a load tiad did not approve, a configuration asked twice. Never success,
  never a plain refusal. The session stays open for the compare, unless
  TIA itself died (below).
- **How `tiad.Openness` answers.** In each pre-download callback it first
  logs the configuration as handed over (its type and its parent's; each
  read dropped if it fails, so a diagnostic never changes how the
  download ends, and type names only, since password configurations pass
  there too), then asks the agent for that one answer and writes it,
  `NoAction` included. When TIA refuses a selection tiad writes, the log
  line names it with the configuration's public members, each enum with
  its value names and each list with its first 20 elements, and never
  reading a property whose name says password, secret, credential,
  token or key, so the next window
  shows what TIA offers instead (#789 stage 4: a hardware load refused
  `KeepOnlineUserManagementData`). A password configuration is never
  described. A configuration counts as written only once its
  write succeeded; one asked twice, an answer it cannot apply, or a write
  that fails cancels the download, and the cancel stands even if TIA
  swallows the exception. Start-after is the request's `startAfter`,
  decided before TIA is called and written in the after-download
  callback (`NoAction` unless decided yes, and always `NoAction` after a
  cancel), never left to TIA's default. Before TIA starts, every
  selection tiad may write is checked against this Openness's own enum
  types. Once TIA's download call is entered, any failure answers
  `outcome_unknown`, whatever its kind, including TIA itself dying inside
  the call (#789 stage 2): detaching tiad's handlers afterwards never
  throws, so a TIA that is gone cannot turn the answer into
  `operation_failed` (`DownloadSteps` in core).
  **What tiad throws back into TIA.** TIA Portal runs in its own process
  and calls tiad's delegates from there: the download's pre- and
  after-download callbacks, the upload's callback, the online handler.
  Whatever a delegate throws goes back to TIA's process, which must
  deserialize it and has none of tiad's assemblies; in #789 stage 2 a
  tiad exception thrown from the pre-download callback killed TIA Portal
  that way. So each of those delegates is only `Boundary.Call` (core): it
  records the failure on tiad's side first (the decider's cancel, the
  question asked, the upload's configuration), logs the reason and each
  check as handed over, then throws TIA a plain `OperationCanceledException`
  with that message and nothing else. How the download ended is read from
  that kept state, never from getting the thrown object back: a decline
  counts only when the decider declined, TIA called no callback after
  it (neither another pre-download one nor the after-download one), and
  what TIA threw carries the decline's token (`tiad-decline:` and 16
  random hex digits, new for every download; TIA's own text never has
  it, however close its words); anything else is `outcome_unknown`. Provisional until a
  download on a CPU shows what TIA does with that cancel.
  **When TIA itself dies** (`ITia.Gone`: TIA Portal's `Disposed` event, a
  handler that cannot be detached from its objects (failing closed: that
  counts as gone even if TIA lives on), or its process gone),
  every project open on it goes with it, and the agent starts TIA only
  once. So the call it died in ends its session (fatal, `outcome_unknown`
  once the download call was entered, `operation_failed` before) and
  names the fix: restart the agent, then compare in a fresh session (the
  read-only after-check). From then on the `tia` gate fails, every call
  that needs TIA is refused with that fix (412 `gate`), a call already
  queued behind the dying one included, and closing a session drops it
  without calling TIA. The `certificate` question's fingerprint is not read yet, so a trust decision
  cannot match it: a TLS check refuses until S2b. All of this is pure code
  in `tools/tiad/core/TiaRules.cs`, unit-tested without TIA.
- **A download TIA asks nothing about.** Siemens calls the callback only
  for a configuration that needs an answer, so a real download may ask
  nothing: then the request alone approved it, it loads, and it succeeds
  only on the evidence above. A dry run never passes a start-after to
  TIA (it is always `NoAction`), so even a dry run TIA loads unasked never
  starts the CPU. A dry run
  has nothing to cancel from then: TIA loads, and the agent answers
  `outcome_unknown`. So **the agent refuses every dry run** (400, before
  TIA hears of it, no CPU claimed) while its TIA side says it cannot
  promise the cancel (`ITia.CanDryRun`): `tiad.Openness` says so until
  S2b shows a cancel at the first check loads nothing. The fakes model
  the dry run the contract aims for.
- **Start-after is decided before TIA is called.** A real download needs
  a `startAfter` decision, or it answers `decision_required` before
  anything reaches the CPU, even when TIA would not stop the CPU. Both
  fakes do the same.
- **Every download is audited**: one log line with the address, the
  question IDs asked (never TIA's text), the acting answers given, the
  decisions (request-supplied names quoted), whether a protection password and a configuration
  password were set (never their values), the hardware attestation
  (quoted, `at=unset` until accepted), what came of a user-management
  reset (`userManagementReset`) and the outcome, refusals included.

- **A dry run** (provisional, see above) cancels at TIA's first
  pre-download check and returns that one as `questions`, with
  `questionsIncomplete: true`: TIA asks one check at a time, so a dry run
  sees no more (and the agent's own `unverified-hardware` question for a
  download that loads hardware, and the kept-devices question, when
  there is one). The
  `id` is one of:
  - `stop-cpu`
  - `reinitialize` (TIA names no DB. Its yes is `StopPlcAndReinitialize`,
    so it is answered only by `resetData: true` with `stopCpu: true`;
    without `resetData`, a gate miss)
  - `overwrite`
  - `consistent-download` (TIA's `ConsistentBlocksDownload`, "Download
    software to device": loading the PLC software as one consistent
    whole. A real software download onto a CPU in RUN asks it right after
    `stop-cpu`, #789 walk-past window; V21 offers only yes). A dry run
    sees only the first check, so it never shows this one: **a software
    download should answer `consistentDownload` up front**. Left out, the
    download cancels there after `stop-cpu` was written, which is
    `outcome_unknown` with the CPU possibly stopped.
  - `alarm-texts` (TIA's `AlarmTextLibrariesDownload`: load the alarm and
    text list texts with the software; acting. Asked third on the bench.
    tiad never writes `NoAction`: texts that disagree with the program are
    not a load)
  - `all-blocks` (`AllBlocksDownload`: load every block; acting)
  - `overwrite` (`OverwriteSystemData`, "Delete and replace system
    data in target"): the bench's hardware loads asked it second, right
    after `stop-cpu` (#789 stage 4), so a hardware download should answer
    `overwrite: true` up front. Acting.
  - `user-management` (`UserManagementDownload`): answered by one of two
    decisions, never both (both yes is a `bad_request`; with no yes, a no
    declines):
    - `userManagementKeepOnline: true` keeps the CPU's online users as
      they are (`KeepOnlineUserManagementData`), only when the spec's
      `cpu.accessControl` is `keep` and no apply on the session ever
      asked for `fullAccessUser`; otherwise it stays unanswered, naming
      why. Passive. On a hardware load the bench's TIA refused it (#789
      stage 4: "The configuration provided is invalid").
    - `userManagementResetToProject: true` resets the CPU's user
      management to the project's
      (`DownloadAllUserManagementDataResetToProject`, which TIA
      preselects on a hardware load and words "Delete user management
      data and disable access control in runtime" when the project's
      access control is off). Acting: it deletes every user the CPU
      holds and sets its access control and users as the project has
      them. tiad gives it only on a hardware download, and only for
      these cases; everything else is refused:

      | Project after the reset | The CPU now, and the evidence | Route |
      |---|---|---|
      | access control `Disabled`, spec `keep` | off: `attestation.cpuAccessControl: "disabled"` | `attestation` |
      | access control `Disabled`, spec `keep` | off: this session uploaded from it (built, OFF) | `upload` |
      | access control `Disabled`, spec `keep` | on: `"enabled"`, and tiad logged on as `nautilus` in this download | `logon` |
      | access control `Disabled`, spec `keep` | on: `"enabled"`, the download asked no credentials, and an equal compare in this TIA instance logged on | `instance-logon` |
      | tiad's `nautilus`, spec `fullAccessUser` | off: `"disabled"` | `attestation` |
      | tiad's `nautilus`, spec `fullAccessUser` | on: `"enabled"`, and tiad logged on as `nautilus` in this download | `logon` |
      | tiad's `nautilus`, spec `fullAccessUser` | on: `"enabled"`, the download asked no credentials, and an equal compare in this TIA instance logged on | `instance-logon` |

      - "spec `keep`": the spec's `cpu.accessControl` is `keep`, no
        apply on the session ever asked for `fullAccessUser`, and the
        project's access control, read by tiad, is exactly `Disabled`.
        The reset leaves the CPU without access control.
      - "tiad's `nautilus`": the spec is `fullAccessUser` as applied on
        this session, the project's access control is exactly
        `EnabledWithAccessControl`, and the request's
        `secrets.fullAccessPassword` is the one tiad's record of the user
        `nautilus` holds (§3.3). After the reset the CPU's Full access
        user is the one tiad logs on as, with the password tiad set, so
        the compare after the load can log on. A password the record does
        not hold is refused: the CPU would end with a password the
        request lacks. A session on which an apply asked for
        `fullAccessRecordOnly`, failed or not, is refused too: its record
        shows only what tiad was told, not what TIA holds, and a wrong one
        would turn the CPU's access control on with a password tiad cannot
        log on with. The refusal lasts for the session only: the record
        stays in the project, and a later session that reopens it and
        applies the same password finds it "unchanged". Marking
        record-only records themselves is a follow-up (#616); until then,
        never reset to a project a record-only apply touched.
      - Every case needs `by` and `text` in the attestation, and
        `cpuAccessControl` one of the two words. Nothing attested is
        refused, naming both.
      - Keep after `fullAccessUser` on the same session, a `keep`
        project whose access control is on (an adopted CPU's users), and
        `EnabledWithAccessControlViaAccessLevel` are refused.

      The `logon` route is decided in two steps. Before anything reaches
      the CPU, it needs `secrets.fullAccessPassword` and an agent
      instance that trusts no certificate blindly (both refused as
      `bad_request` or `decision_required`, "nothing was sent to the
      CPU"). When TIA asks the check, tiad answers reset only if this
      download logged on as `nautilus` (§3.9) and answered nothing no
      since. tiad reads TIA asking the check as the CPU having taken the
      logon (an inference the bench window checks, §3.9). If the
      download did not log on, tiad lets the reset there only by the
      `instance-logon` route (below), and otherwise refuses it, naming why
      and the fix: compare first, then download again; restart the agent
      if the compare asks no credentials either (tiad retires a TIA
      instance only after a blind trust, so closing sessions does not
      give a fresh one); or attest `disabled`. The other routes rest on the CPU's access
      control being off, so a CPU that asked credentials in the download,
      whatever tiad answered (TIA may go on after a no), refuses them the
      same way, as does a download in which tiad answered any question
      going online no (a credentials question may be refused before tiad
      can tell what it is). That guard is best effort: a TIA instance that logged on
      to the CPU earlier may ask no credentials at all (§3.9). A refusal
      at TIA's check after an
      acting answer (`stop-cpu` on the bench's order) is
      `outcome_unknown`, carrying the reason. The CPU's logon checks the
      CPU's users, not the project's, so the restore of an as-found
      project with no users logs on as `nautilus` all the same (the
      fakes model it; the bench window proves it).

      **The `instance-logon` route (#789 P1 fallback).** TIA may keep a
      logon for its instance's life and ask no credentials in a later
      download, or ask its user-management check before credentials.
      Either way the download has not logged on when TIA asks. The
      `logon` route, let before TIA, is then let at TIA's check as
      `instance-logon` when:
      - the download asked no credentials and answered nothing no before
        the check (one that asked and did not log on contradicts it);
      - this agent's TIA instance holds the evidence of a compare (the
        `compare` and `verify` calls, and the compare right after a
        download) to the same address that logged on as `nautilus` with
        the request's `secrets.fullAccessPassword`, with no blind trust,
        and came back equal.

      The agent keeps that evidence in memory only, per address: the
      instance it was made in, and the password as an HMAC under a random
      key made for it, never written or logged. It holds across session
      closes (the restore runs from another session) and goes when
      anything could change or contradict what it shows: any blind trust,
      a new or retired instance, a download to the address that may have
      acted (one TIA ended cleanly, loading nothing, with no acting
      answer, keeps it; the compare after a load may record it again),
      a credentials question on the address that tiad answered no with a
      password, or answered with another password (upload, fingerprint,
      compare, download), and a compare that failed after TIA asked
      credentials. Otherwise it lasts the instance's life, with no age
      limit. A practical way to earn it is to verify the last deploy (its
      archived project compares equal). The audit says
      `given:instance-logon`, with a line naming the evidence (when,
      which call, which session). It is a second loosening, on #616 with
      the first.

      The same knowledge tightens the off routes: once tiad answered
      credentials for an address in a TIA instance, `attestation` and
      `upload` resets to it are refused at TIA's check for the rest of
      that instance, since TIA may ride on the kept logon and ask the
      download nothing. If the CPU's access control really is off, restart
      the agent.

      Openness V21 offers no online "Reset to factory settings" or memory
      reset for tiad to fall back on (reflection over its assemblies,
      2026-11-22): only `ResetModule` (`NoAction`, `DeleteAll`), a check
      TIA may ask inside a download, which tiad does not answer. Past
      these two routes, the fallback is physical, at the bench.

      **A loosening (#789 option 1, naut-lead 2026-11-22, a tighten-later
      candidate on #616).** Before this, tiad never reset a CPU whose
      access control was on. The `logon` route does: it deletes every
      user such a CPU holds, and may turn its access control off, on the
      strength of tiad holding the password of a user the CPU took. It
      exists so that every load of the access-control window, the restore
      included, is tiad's (James: "never have to touch TIA Portal").

      The upload route assumes an upload brings the CPU's access control
      into the project, and only the bench CPU (`Disabled`) has been
      uploaded. It is built and tested but OFF (`UploadRouteEnabled`,
      naut-lead 2026-11-21), and turned on (agent and Go together) only
      with a bench upload of a CPU with access control on that reads back
      as not `Disabled`. Until then every refusal says it is not yet
      available.

      A reset given, then a cancel at a later check, is
      `outcome_unknown` naming `user-management`. The audit line says
      what came of it
      (`userManagementReset=unset|refused|allowed:<route>|given:<route>`:
      `unset` when no reset was asked or the download ended before tiad
      checked it; `given` once tiad answered TIA's check reset, even if
      TIA then refused the write, the safe side; `refused-at-check:<route>`
      when one let before TIA was refused at TIA's check, which also has
      its own `audit user-management-reset` line). A successful download
      returns the route (`userManagementReset`), and the deploy record's
      outcome line carries the route of a reset tiad gave whatever the
      end, so a download in doubt after one says by which route the CPU's
      users may have been deleted.
    Updating the CPU's users (`UpdateUserManagementDataButKeepOnlinePassword`)
    is never tiad's choice.
  - `identification-data` (`LoadIdentificationData`): answered only by
    `identificationDataLoadNothing: true`. Passive.
  Every other download configuration V21 defines (memory card,
  protection level, initialise or reset memory, selective delete, H
  systems, web applications, HMI data and the rest; the full list is on
  #789) is `other` and refused.
  - `start-after`
  - `password`
  - `configuration-password` (TIA's `PlcMasterSecretPassword`: the
    password protecting the configuration data, answered only by
    `secrets.configurationPassword`; unproven until S2b)
  - `certificate` (detail is the fingerprint)
  - `kept-devices`: the agent's own question, never TIA's, asked when the
    last apply kept devices as found ("Which CPU an apply uses"). `objects`
    names them.
  - `unverified-hardware`: the agent's own question, asked of every
    download that loads hardware; answered only by
    `acceptUnverifiedHardware: true` with an `attestation` (above).
  - `blind-trust`: the agent's own question, asked of every download, a
    dry run too, in a TIA instance that trusted a CPU's certificate
    blindly (§3.8); answered only by `acceptBlindTrust: true`, checked
    before anything reaches the CPU. `false` is `declined`. The yes
    answers no TLS question the download asks itself: that still takes
    `trustCertificate`. The error's data and a successful download carry
    `blindTrust`, the record it rode on, for the deploy record.
  - `trustCertificate` also answers TIA's TLS question going online, for
    the download and the compare right after it (a verify takes its own
    `trustCertificate`), #2177: Trusted only when every certificate TIA
    presents has exactly that SHA-256, read again after the answer is
    written; any other certificate, none, or one tiad cannot read stays
    not trusted. A pinned trust is not a blind one: the password still
    goes and no blind-trust record is made. Each answer is an
    `audit online-tls` line. A pin is compared in one form, the same in
    naut and tiad: `:` and spaces dropped, lower case, then exactly 64
    hex characters; anything else is `bad_request`. TIA keeps the trust
    in its instance and asks nothing again for that CPU, so tiad records
    the fingerprint it trusted as pinned per address and instance
    (`PinnedTrusts`): a later download or verify there pinning another
    certificate is refused before going online, naming the trusted one,
    and a pin TIA asked no question for is audited `answer=not-compared`
    ("pin not compared: TIA asked no certificate question").
  - **A pin must have been compared with something (#2218, `PinGate`).**
    TIA also asks nothing when the project holds the CPU's certificate, so
    silence alone proves no pin. The replies of a download, a dry run, a
    verify and an online say what the pin was compared with, in
    `certificateCheck`: `compared` (TIA presented exactly it now),
    `compared-earlier` (to an earlier operation in this TIA instance, with
    no hardware load or blind trust since) or `compared-project` (TIA asked nothing, and
    the project's own certificate, the CPU's `PlcCommunicationCertificate`
    exported without its key, is exactly it). It is absent without a pin.
    Anything else is `409 certificate_not_compared`, naming the project's
    certificate if it can be read. After a hardware load that may have
    loaded, the certificate trusted before it vouches for no pin, and
    pinning the new one takes an agent restart, since TIA's silence could
    rest on the old trust. In an instance with a blind trust, neither the
    project's certificate nor a compare from before that trust vouches for
    a pin; a compare after it does. A
    download refuses at TIA's
    first check (TIA is online by then), before anything is answered or
    loaded, so its record says not loaded. On the bench (1510SP, TIA V21)
    TIA asks about the certificate going online and has never asked it as
    a pre-download check; one that came after another check would be
    refused at that one, with nothing loaded. If TIA asks no check at all,
    the compare after it refuses and the outcome is unknown. A verify and
    an online refuse after going online: the logon may have reached the
    CPU by then, over the TLS connection TIA itself trusted.
  - **An upload's pin is compared before the upload.** Inside an upload TIA
    asks to trust the CPU but shows no certificate, so a pin could match
    nothing there; going online from the project, it shows it (bench
    1510SP, TIA V21, 2026-12-28). So an upload with `trustCertificate`
    first takes the project online with the pin and offline again, by the
    rules above, and then uploads in the same TIA instance, which rides on
    that trust. A pin compared earlier in the instance needs no second
    look. The check comes before anything in the project changes: a pin
    that does not hold leaves the session as it was, and no password is
    sent before it held. Only `compared` and `compared-earlier` count. The
    project's own certificate does not: an upload deletes the project's
    station, TIA drops that trust with it, and then asks to trust a
    certificate it does not show (same bench). That is a `bad_request`
    that says to upload into a new project. When the CPU asks credentials, one upload may answer
    them twice, once in the check and once in the upload. An upload that
    asks to trust a certificate all the same is answered no. A project that
    cannot be taken offline after the check uploads nothing and stays held
    until the session is closed; the session refuses downloads until then.
  - `other` (the check's own text).
- **A real download** answers each question only from `decisions`.
  - The first check the request does not answer fails the call with
    `decision_required`, naming that one, and nothing is loaded; answer
    it, and TIA may ask another. After an acting answer it is
    `outcome_unknown` instead (above).
  - `stopCpu: true` needs `resetData: true`, and a download without
    `resetData: true` needs `layoutDigest`; both checked before anything
    reaches the CPU (`bad_request`, nothing sent). The data layout gate
    (below) decides the rest. An agent older than #1341 refuses
    `decisions.resetData`, one older than the gate has no layout call, and
    naut says to reinstall it.
  - A download that loads hardware needs `acceptUnverifiedHardware: true`
    and an `attestation`, checked before anything reaches the CPU
    ("What a download verifies", above).
  - `decisions.keptDevices` must name exactly the kept devices, checked
    before anything reaches the CPU. Missing, or naming another set (an
    older yes carried by a script), it fails with `decision_required`.
    No kept devices, no question, and a `keptDevices` answer then refuses.
  - tiad never picks a default.
  - An `other` question always refuses, so a check tiad has never seen
    cannot be answered by accident.
  - `tiad.Openness` does not read a `certificate` check's fingerprint
    yet, so on a real CPU it always refuses. TIA's `reinitialize` check
    names no DB (bench 1510SP, 2026-11-24); the layout gate names them.
  - A password answer is passive: a decline after it is still a clean
    refusal, though TIA may already have used the password to log on to
    the CPU. That changes neither the CPU's program nor its mode.
- **`address`** must be in `TIAD_TARGETS`, or the call fails with
  `target_refused`. It must also equal the station's `cpu.address`
  (one station spec per CPU). In v1 this rules out a first download to a
  CPU that still sits at another address, and changing a CPU's address
  through a download. On the bench the address is already set.
- **The project must be fully compiled** (hardware and software) since its
  last change (`not_compiled` otherwise). A change that fails part-way
  counts as a change.
- **One project per CPU.** The first download from a session, a dry run
  included, claims the CPU for that session until it is closed (a broken
  session keeps the claim). Another session's download to that CPU is
  `busy`. Since tiad holds one session at a time (§3.2), a second session
  cannot open while the first is open, so the claim stays only as a
  backstop.
- **An upload replaces the project with the CPU's program**: the
  project no longer matches its spec, so a download needs a spec applied
  and a compile again. Compare and export still know the CPU.
- **An answer of no** to `stop-cpu`, `overwrite`, `consistent-download`
  or `certificate` fails
  the call with `declined`, and nothing is loaded (after an acting answer,
  `outcome_unknown`). `start-after: false` is
  a decision, not a refusal: load and stay in STOP.
- **`announced`** must be true for a real download. It records that the
  shared-CPU rule was followed (tell naut-lead first). It is a convention,
  not a safety.
- **`state`** is the CPU's mode afterwards, `RUN` or `STOP`, as TIA's
  download messages say it (`stateSource: "tia-message"`, above); absent
  when TIA said nothing.

**The deploy record (D7, §7).** Every real download is recorded under
`TIAD_DEPLOYS_DIR`, which is outside the work dir, so the files API never
reaches it. A dry run, and a download tiad refuses itself, leave no record.
A dry run can leave none only while it cannot load. Before `CanDryRun` is
ever true for `tiad.Openness`, a dry run that TIA loads without asking must
get a record too, just as it must get the hardware opt-in (#1180 review).
- **Archive first.** Once every refusal tiad makes itself has passed, the
  download's own TIA work item does the following:
  - It saves the session's project and archives it (`.zap21`).
  - It flushes the archive to disk, hashes it and moves it to
    `archives/<sha256>.zap21`. A file already at that name is replaced,
    never taken by its name.
  - It writes an intent line to `deploys.jsonl`.
  - Only then does it call TIA's download.

  Because this is one work item, what is archived is what TIA loads. An
  archive or an intent line that cannot be written refuses the download
  (`operation_failed`, "nothing was sent to the CPU").
- **The intent line** holds the following:
  - the deploy id, the session, the project and the address;
  - `hardware` and `software`;
  - `source`, `{commit, hash, claimedBy: "caller"}`. This is the caller's
    claim; tiad checks only its shape. A commit is 40 or 64 lower-case hex
    digits, and a hash is `sha256:` and 64 more. Any other shape is a
    `bad_request`;
  - `outsideChanges`, `{by, verdict, deploy, claimedBy: "caller"}`, only on
    a download that carries it (#789). It is the operator's accept of a
    download onto a CPU whose deploy record says it was changed outside
    nautilus, or cannot say:
    - `by`: who accepts, not blank, at most 200 bytes;
    - `verdict`: what the caller's verify of the last deploy found,
      `different`, `broken` or `unreadable`, or `other-project` when that
      deploy (which may still compare equal) loaded another project than
      the one this download builds on, a restore or another deploy
      (#1272);
    - `deploy`: that record's id, at most 100 bytes, required unless
      `unreadable`.

    `naut siemens deploy --accept-outside-changes` sends it, so an
    overwrite of someone's change is on the record. tiad checks only its
    shape; any other shape is a `bad_request`. Both audit lines (the
    intent's and the download's) carry it, quoted, as
    `outsideChanges={by=... verdict=... deploy=...}` or `unset`; on a
    refusal a part over its limit is written by its size only;
  - `tia`, `{version, openness, agent}`;
  - `archive`, `{file, sha256, bytes}`;
  - the attestation of a hardware load, the kept devices, and the blind
    trust the download was checked against.
- **An outcome line on every end.** `status` is one of:
  - `loaded`: TIA loaded and the compare right after it was equal;
  - `not-loaded`: a check cancelled the download (`decision_required`,
    `declined`), or TIA failed before it asked one (`operation_failed`).
    An internal error of tiad's own during TIA's download is
    `outcome_unknown`, not `operation_failed`;
  - `in-doubt`: everything else, `outcome_unknown` included.

  The line also holds `outcome` (`loaded` or the error's kind) and the
  evidence: `state`, the blocks, `hardwareVerified`,
  `userManagementReset`, the acting answers, and the fingerprint read after
  the load. A failure carries its message, at most 4000 characters.
- **When the outcome line is missing.** A record with an intent line and no
  outcome line lists as `in-doubt`: the agent died during the download. An
  outcome line that cannot be written leaves the load as it is. The
  response then says `deploy.recorded: false`, with `recordError`. An error
  after the intent line names its record in `data.deploy`.
- **The fingerprint after the load.** After a load that compared equal,
  tiad reads the CPU's fingerprint (§3.8) in the same session, through the
  fingerprint call's trust path and audit line (with `deploy=<id>`).
  - `DownloadId` names the load.
  - `Hardware` changes on the first tiad load and on a user-management
    reset. #789 stage (C) saw it change on the first hardware load and stay
    the same on the next one.
  - Its opt-in is the request's own, `fingerprint.trustUnverifiedCertificate`.
    The bench CPU's read asks TLS trust, while its download does not. With
    that opt-in, TIA's instance trusts blindly from then on, so a later
    download in it needs `acceptBlindTrust`. Close the session after a
    deploy: the agent then retires that instance.
  - A read that fails is recorded (`fingerprintError`) and changes nothing
    of the verdict. A failed read with the opt-in may still have trusted,
    so the instance counts it as trust. `blindTrustAfter`, in the response
    and the outcome line, is the instance's trust once the read ended,
    whether it read or failed.
  - A CPU with access control on has no fingerprint to read (§3.8, #1336):
    the response and the outcome line say `fingerprintUnavailable` (why,
    naming verify) in place of `fingerprintError`. It is not an error: the
    load stands, nothing was trusted, no password was sent, and the
    logged-on compare after the load is the reference.
- **Retention.** Every attempt past tiad's own refusals keeps its archive,
  including one a TIA check cancels. Nothing prunes them yet. A full disk
  refuses every download, which is safe but is an outage. Pruning is a
  follow-up (#616).
- **The response.** A successful download returns `deploy: {id, archive,
  source, outsideChanges?, fingerprint, fingerprintError?, fingerprintUnavailable?, downloadId?, blindTrustAfter,
  recorded, recordError?}`. `GET /v1/deploys` lists the records.

**Verifying a deploy (D1b).** `POST /v1/deploys/verify {deploy}` answers
whether the CPU still runs a deploy. It changes nothing on the CPU, in the
archive or in the journal (the compare touches only the verify's own copy);
an `audit verify ...` line says what it found or why it failed.
1. **The record.** The verify's session is reserved first (TIA V21 opens
   one project per instance), so a verify while another session is open is
   `busy`, naming it, before anything is read or copied. tiad then finds
   the deploy by id (`not_found` otherwise). Its address must be a target
   (`target_refused`); a record whose address is not an IPv4 address is
   **`broken`**.
2. **The archive.** tiad copies the archive into a staging directory of
   the verify's own under `TIAD_DEPLOYS_DIR` (`staging/v-*`, never the work
   dir) and hashes the copy. A copy whose sha256 is not the record's, an
   archive that is gone, or an archive entry tiad does not write makes the
   verdict **`broken`**, never `equal`. A broken archive is never opened,
   and `changedOutside` is `null`.
3. **The session.** The copy is opened (retrieved) as the verify's
   session, project `deploy:<id>`.
4. **The address.** tiad reads the address of the archived project's CPU,
   as the fingerprint read checks it. If it is not the record's address,
   the verify is refused (`cpu_mismatch`, `data: {recordAddress,
   projectAddress}`) before anything goes online: a record and an archive
   that disagree name no CPU to compare. The record's address is used,
   never a station the caller puts: a PUT would change the project under
   verification. What this cannot catch: a journal line edited to carry
   another record's whole archive entry for the same CPU verifies that
   archive, under the wrong id.
5. **The compare.** The device pin is checked, then the compare runs as a
   session's compare does: `equal` or `different`, with the differences
   and the blocks.
6. **The fingerprint, when asked.** With `fingerprint`, tiad reads the
   CPU's fingerprint after the compare, through the fingerprint call's
   trust path. `downloadIdSame` and `hardwareSame` say whether those items
   are the record's (`null` when either side has none). A `DownloadId`
   that differs means the CPU was loaded since, whatever the compare says.
   A failed read is `fingerprintError` and leaves the verdict as it is. A
   CPU with access control on is `fingerprintUnavailable` (#1336): no
   read, no error, and the verdict, from a compare logged on as
   `nautilus`, is that CPU's reference.
7. **The close.** The session is closed, as a `DELETE` closes one (a
   blindly trusting instance is then retired), and then its staging is
   removed. A close that fails keeps the session, broken, with its staging;
   the verdict is still answered, with `closeError` naming the session to
   close again (a failed verify's error says so too). A `DELETE`, or the
   idle reaper, closes it later and removes the staging.

`latest` is the newest record for the address that may have loaded it
(`loaded` or `in-doubt`). `changedOutside` is set only for a `loaded`
record that compared: `true` when it is `latest` and compared `different`,
since the CPU then changed without a deploy of this agent; `false`
otherwise (a superseded record is expected to differ). It is `null` for a
record that is not `loaded` (an in-doubt one that differs may simply not
have loaded), and while the journal has lines tiad cannot read
(`unreadableLines`), since one of them may be a newer deploy. A changed
`DownloadId` is reported beside it, not folded in.

#### Data layout (#1341)

Measured on the bench S7-1500 (FW 3.1, TIA V21, 2026-11-24):
`DownloadOptions.Software` loads every block, and TIA's first check is
StopModules; the load in STOP returns every data block to its start
values, retained ones included. `SoftwareOnlyChanges` loads in RUN and
keeps every value for an unchanged redeploy, a byte-identical re-import
and a body change. A data block whose layout changed makes TIA ask
`DataBlockReinitialization` in RUN, naming no block; with the CPU already
in STOP it asks nothing and resets that block, retained values included.
So the agent decides before anything reaches the CPU.

- **Signal.** Each program block's and PLC data type's XML export
  (`ExportOptions.WithDefaults`), the root object's `<AttributeList>` as
  the XML parser reads it back, hashed (SHA-256) with the object's
  Openness type. It holds the interface with every member and start
  value, the number, memory layout and reserve, retain settings and an
  instance DB's FB. Measured on the TIA VM (2026-11-23): stable over
  byte-identical re-imports and a body change; it moves exactly where a
  layout changed, a UDT's holders and an FB's instance DB included (TIA
  writes their members out). TIA's dates are no signal: every import
  recreates every block and moves them all. Every block and type in the
  PLC is read, a customer's too: the download loads the whole program.
  One that does not export is unreadable, never left out. A PLC tag
  table's user constant (an array bound) is an object too, its data type
  and value hashed; a data block names it in quotes, so the naming reaches
  it. Technology objects and software units are read as unreadable (tiad
  reads neither's layout yet): a PLC that holds one needs `resetData` on
  every download.
- **Baseline.** The layout is recorded in the deploy's intent line
  (`layout: {scheme, tia, objects: [{name, kind, type, hash}]}`), from the
  same work item that archives what loads. It is the baseline only when a
  verify by this agent found the CPU equal to that very deploy, its newest
  load (loaded or in doubt), within the last hour, and the journal holds no
  line the agent cannot read, and that deploy loaded this session's
  project (another project's layout is no baseline, an equal one too).
  Any download forgets that verify. The verify's age is read off a
  monotonic clock.
- **Adopt baseline (#1347).** The first deploy after an adopt has no
  record of its own project on the CPU, so the session can hold its own
  baseline: `POST /v1/sessions/{id}/compare {layoutBaseline: true}` reads
  the layout of the project as opened, in the compare's own TIA work item,
  right after the compare found it equal to the CPU. tiad takes it only
  when the session is untouched, the compare was equal, the agent has no
  UI (a person could change the project in TIA's window) and the CPU's
  journal reads whole; the answer says `taken` with an id
  (`adopted:<16 hex of the objects' hash>`), or why not, and the layout
  check gives that reason as its `noBaseline`. Untouched is default-deny:
  the router marks a session touched before any call under
  `/v1/sessions/{id}` runs, failed or not, except compare and export,
  which only read (`UntouchedRule`; a contract test walks every
  route the agent registers, so a route added later touches it unless
  someone puts it on that list). The baseline stands for the hour, while
  no download reached that CPU since (a per-CPU load count every download
  bumps, the session's own included) and the CPU's journal head is the one
  it was taken at. It wins over the journal's baseline; the record names
  what the gate compared with (`layoutBaseline`), and later deploys use
  the journal as before. Measured on the TIA VM (2026-11-24): an adopted
  project's layout reads with nothing compiled in the session, the same
  hashes as the source project compiled, stable over reads and the
  station apply; after nautilus's import and full compile no customer
  object moved (8 and 308 objects), about 10 s for 308. An object archived
  inconsistent does not export: unreadable, so changed.
- **Read after the compile.** Blocks just imported are inconsistent until
  the full compile, and TIA exports no inconsistent object, so a layout
  read between import and compile finds nautilus's own blocks unreadable
  (TIA VM, 2026-11-24). The layout check and the download's read stay
  after the compile; never move them earlier.
- **Scheme and TIA version.** The record names the hashing scheme
  (`attributes-v1`) and the TIA version that read it. A record of another
  scheme or another TIA version is no baseline. Any change to what is
  hashed bumps the scheme, and a TIA upgrade changes the version: either
  invalidates every recorded layout, so the next deploy to each CPU needs
  `resetData`, and the refusal says which of the two it was.
- **Rule.** Any object whose hash moved, or that was removed or is
  unreadable, needs `resetData`; so does a download with no baseline (the
  whole program loads, `Software`), and one that loads hardware. An object
  whose hash did not move passes, which covers a body-only change. So
  does an added object of a kind in `AddedKeepsData` (OB, FB, FC, global
  DB, instance DB, PLC data type, #1347): no unchanged object can use it
  (its own hash would have moved), and a new data block holds nothing to
  lose; each kind is there because a bench row in RUN and in STOP showed a
  load adding it keeps the CPU's data. Any other kind added needs
  `resetData`. Every further exemption needs its own bench row in RUN and
  in STOP.
- **Naming.** The data blocks that may be reset are each data block whose
  own layout changed, and each whose layout uses a changed, added or
  unreadable object, however deep, by the names its export uses (quoted
  data types, an instance DB's FB). Holders do not carry a UDT's own start
  values, so naming walks the names, not TIA's expansion. A new data block
  holds nothing to lose; a removed one is named last (its values go). No
  baseline, hardware, or any unreadable object (its layout and references
  are unknown): every data block. Only changes that reach no data block
  (a function's or an OB's interface, an FB with no instance, a new block,
  a constant no data block uses) name none.
- **Call.** `POST /v1/sessions/{id}/layout {address, hardware}` on a
  compiled session answers `{scheme, tia, baseline, noBaseline, changes:
  [{name, kind, type, change}], dataBlocks, allDataBlocks,
  resetDataNeeded, why, digest}`. It reads the project only. The digest
  names the layout, the baseline and the hardware flag. A download reads
  the layout again in its own work item, before the deploy record: a
  `layoutDigest` that is not the layout's, or a layout that needs
  `resetData` the request does not give, is `decision_required` (the
  agent's own `reset-data` question, its objects the data blocks),
  nothing recorded, nothing sent.
- **Options.** `Software` only with `resetData` and no baseline, or with
  hardware; otherwise `SoftwareOnlyChanges`.
- **RUN backstop (gate miss).** Without `resetData`, TIA asking
  `stop-cpu`, `reinitialize` or `all-blocks` means the gate missed a
  change: tiad never answers it, cancels the download there
  (`decision_required`, or `outcome_unknown` after an acting answer), and
  logs `audit layout-gate-miss`. `NoAction` is never written.
- **Tighten later (#616).** The one-hour verify window; whether a start
  value change alone keeps the data (hashed today, so it needs the
  consent).

### 3.6 PROFINET's requirements (#723)

| | Need | Call |
|---|---|---|
| P1 | Install the GSDML from `naut profinet gsdml` | `gsd/install` |
| P2 | Device in the IO system: explicit name and IP, modules by ID, update time | `station` |
| P3 | Compile, download HW+SW, RUN, announced first | `compile`, then `download` with `startAfter` and `announced` |
| P4 | Device state and its I/O | Not through TIA (§4) |
| P5 | Change or remove a module, download again | Edit the spec, `station`, `download` |
| P6 | 1510SP as an I-device, export its GSDML | `iDevice:` in the spec, `export {gsdml}` |

Layer 2: a download addresses the CPU by IP and should work across a router
*(verify in S2)*. Only DCP functions need layer 2 (accessible devices,
naming a device by hand), and tiad uses none of them, because the IO
controller names its devices from the hardware config.

### 3.7 Licence

Openness comes with STEP 7, and Professional is needed for the S7-1500
*(verify)*. D1: we run on the trial licence, and the TIA VM is recreated
from the golden image for testing, so every clone starts with its own
fresh trial. The golden image never starts TIA, so no trial time is baked
into it. **S2a found that a headless Openness start does not activate the
trial:** TIA starts, creates a project, and then refuses the first call
that needs STEP 7 ("Necessary license 'STEP 7 Professional' is missing"),
and the first start leaves no licence state behind. So a licence has to be
in place before tiad is useful: the trial, activated once through TIA's
own UI, or a real one. Until TIA's first start the `licence` gate is
`unknown`; it latches `failed` at the first licence refusal, from the
start or any later call, and then every call that needs TIA fails with
`gate` until the agent restarts.

**Redone on every clone.** Nothing survives one, by design:

- the tiad install and its token. The token file is new, so clients
  re-read it.
- the Openness allowlist entry;
- GSDML installs (`gsd/install`);
- the work dir and every project in it (rebuilt from the repo per deploy);
- the TIA licence state (a fresh trial);
- the device pins (§3.8). A fresh clone trusts the CPU again on its first
  upload, unless the pin is set by hand (`POST /v1/pins/{address}`) before
  its first contact.

**Kept outside the clone:** everything in git, meaning sources, the
station spec and an adopted project's archive.

### 3.8 Pins: trust on first use, then pin

Plan and decisions: #789 (the plan, approved 2026-11-19; the device-pin
fields, decided 2026-11-20). The bench CPU uses secure PG/PC communication,
and TIA shows no certificate to check (S2a Gate B), so the first contact
is trusted as found and what was found is pinned.

**The device pin (built).** The first upload from a CPU pins its identity
per address: its **order number and firmware**, read from the station the
upload brought into the project. The response says `pin: "first-trust"`,
and the audit line names the fields the pin holds.

An upload that pinned the CPU's certificate (`trustCertificate`) makes no
device pin and says `pin: "none"`: the certificate already says which CPU
it is, and a read-only call must not make every later one need a device
attestation. An existing device pin is still checked. An upload without a
pinned certificate makes the device pin as before. Once a CPU has one:

- every upload must report the same identity (`pin: "matched"`);
- every compare and download, a dry run included, first reads the CPU's
  identity online and must match. This happens before the CPU is claimed
  and before TIA's download begins;
- a different identity fails with `device_changed`, naming the pinned and
  the new values. The pin stands;
- an identity that cannot be read fails with `device_unverified`, unless
  the request carries the operator's **device attestation** (below).
  `tiad.Openness` has no proven online read yet (#789), so today every
  online call to a pinned CPU (verify, compare, download and dry run,
  online, fingerprint read) reads no identity. The fail-closed design
  (decided on #789, 2026-11-20) refused them all, so an `--adopt upload`
  locked its CPU against every later download, the restore path included
  (#1325). A re-pin records a new identity but does not lift this, and no
  call removes a pin.

**The device attestation (#1325, a loosening to tighten later on #616).**
Where tiad cannot read the identity, a request may carry
`deviceAttestation: {by, order, firmware}`: the CPU's order number and
firmware as the operator read them off the device itself (its label or
display), and who did. naut sends it with `--attest-order` and
`--attest-firmware` (deploy, verify, show --online). Decided by the
coordinator on 2026-11-23 under the rule that a refusal of our own that
blocks a needed load is loosened narrowly, audited, and named here.

- It is used only when tiad's TIA side read no identity at all. An
  identity tiad does read wins: a read that differs is `device_changed`
  whatever is attested, and one read but unusable (a field missing) stays
  `device_unverified`. To an unpinned CPU it is not used.
- It is compared with the pin at the pin's precision: the order number
  without spaces or ASCII case, the firmware on the pin's parts (a `V3.1`
  pin matches `3.1.3`, `V3.1.3`, `V3.01`; not `V3.10.1`). A difference is
  `device_changed`, named as the attestation's, and nothing is sent.
- It cannot stand in for every pin: a pin holding a serial number or a
  MAC (an attestation states neither), a pin whose firmware is no version
  (re-pin it as one), or a firmware stated less precisely than the pin's
  (`V3` against `V3.1`), is `device_unverified`.
- It never adds or changes a pin: no call that takes one writes the pins
  directory, and the upload, which pins on first trust, does not take it.
- Every use is audited (`audit pin attested call=... pinned=...
  attestation={by=... order=... firmware=...}`, and a refused one as
  `device-changed` or `unverified`). A download's response and its deploy
  record keep it as `deviceAttestation: {by, order, firmware, pinned, at}`.
- A malformed one (`by`, `order` or `firmware` empty, a control character,
  an order or firmware that is not printable ASCII, a field over its cap,
  a firmware that is not `V3.1.3` or `3.1.3`) is `bad_request` on every
  call that takes it, before anything else. It is never accepted inside a
  verify's or a download's `fingerprint` options.
- Only a download's response says the check rested on an attestation;
  verify, compare, online and fingerprint say it in the audit log only
  (a follow-up on #616).

It is weaker than a read: it trusts what a person says the label shows.
It goes once an online identity read is proven.

**What it catches, and what it does not.** The device pin catches a
different model, or firmware of another major.minor version, at the
address. The firmware it holds is the station's configured version
(`V3.1`), not the CPU's full one: the bench CPU runs 3.1.3, and a patch
update (3.1.2 to 3.1.3) is not in the project, so it is **not** caught. A
future online read returns the full version; the plan is to compare the
firmware at the pin's precision (a `V3.1` pin matches any 3.1.x), with a
three-part value recorded only through an audited re-pin and then compared
exactly. That is a rule change in both copies, made with the read. It
does **not** catch an identical CPU swapped in, and it does not catch a machine in the middle
on the first contact. The serial number and the MAC address would catch a
like-for-like swap, but the uploaded project holds neither. So they are
fields of the pin now, held as **not read** (`null`, never `""`, which
could match), and filled only by an audited re-pin once an online read of
them is proven. A field the pin holds must be read again on every check:
one that was not read fails closed. Nothing catches a like-for-like swap
yet. The certificate pin below is meant to, once S2b proves it.

**The certificate pin (after S2b, not built).** After nautilus's first
download, the project owns the CPU's communication certificate. tiad will
pin its SHA-256 per address, require TIA to ask no TLS question for a
pinned address, and refuse the blind upload opt-in there.

**The fingerprint read (built).** `POST /v1/sessions/{id}/fingerprint`
goes online from the session's CPU, reads what TIA's fingerprint service
reports for the CPU, and goes offline (after a failure, as far as TIA
still answers: the project may stay online if TIA is failing). It writes nothing and
saves nothing. On the bench CPU (#789 stages 1b and (C)) it returns eight
items, in TIA's order and named as TIA names them: `TextLists`,
`Hardware`, `Certificates`, `Routing` and `Connection` checksums,
`DownloadId`, `ChangeCounterPersistent` and `ChangeCounterRetain`.

- **They are checksums and counters, not the CPU's identity**: no order
  number, no serial, no program checksum. They say whether what the CPU
  holds changed. `DownloadId` and both counters changed on every bench
  load. `Hardware` changed on the first tiad hardware load and stayed the
  same on the next, an identical one. That first load also reset the
  CPU's user management, and one observation cannot tell which of the two
  changed it: read it as "the first tiad load or a user-management reset
  changes it once" until more loads show which.
- **It fails, never answers part of a read**: the CPU not reached
  online, any question not answered, any failure in TIA's side, no
  items, an item with no identifier, one named twice, more than 64, an
  identifier over 128 bytes or a value over 1024 bytes. A failure leaves
  nothing to compare against.
- **Same gates as a compare, before the read:** the session's CPU
  address, `TIAD_TARGETS`, and the device pin (whose check reads the
  CPU's identity through TIA when a pin exists).
- **Journalled:** every read, refusals too (a bad request, a gate), is an audit line with each
  item quoted, what it trusted, and the instance's blind trust before and
  after it.
- **The call sequence is bench-proven** (the stage-1b probe build). The
  fail-closed shape is proven on the fakes only. TIA's portal service
  alone, with no project online, never reached the bench CPU (stage 1),
  so the read goes online from the project first.

**Blind trust (built).** Going online and comparing ask no TLS question
on the bench CPU, but the fingerprint read asks one ("certificate not
matching", no certificate shown), and an upload may. Only the request's
`trustUnverifiedCertificate: true` answers it, blindly; without it the
read fails, naming the opt-in. TIA then keeps that trust **for the rest
of its instance**: a later read without the opt-in asks nothing and
succeeds. Nothing is saved, and a TIA restart forgets it (stage 1b). The
agent records the instance's blind trust (`blindTrust: {since, call,
session, address, questions}`, `since` by tiad's clock) and keeps it for
as long as that instance runs:

- the first trust sets the record and is an audit line; later ones are
  logged beside it;
- a call that took the opt-in and then failed in TIA's side counts as
  trust (`questions: ["unknown: ..."]`), since TIA may have trusted before
  it failed. That includes a failure before going online (no CPU, another
  address): the safe side, since tiad cannot tell how far it got;
- every later fingerprint read, compare, upload and download reports it
  (`blindTrust`, `null` while there is none) and journals it: a compare
  before it goes online, a download as the TIA thread read it just before
  TIA's download (never a trust given later, while it ran);
- a download, a dry run too, that would ride on it is refused before
  anything reaches the CPU (`blind-trust`, §3.5) unless it says
  `decisions.acceptBlindTrust: true`. The other fix is a TIA instance
  that trusts nothing: close every session (below), or restart the
  agent. The check runs again on
  the TIA thread just before TIA's download, so a trust a queued call
  gave in between is caught too; that refusal comes after the pin check
  and the CPU's claim, and says TIA's download was not called.
- a fingerprint read refused for a certificate question alone names the
  opt-in; one refused for credentials or a question tiad does not know
  does not, since the opt-in answers neither.

- **the instance is retired once no session is left on it** (#789 D1):
  when the last session's close ends (a `DELETE`, or the idle reaper)
  and the instance trusted blindly, tiad disposes TIA Portal and waits
  for its process to exit (up to 120 s). The next call that needs TIA
  starts a new instance (about 8 s on the bench machine, plus a cold
  project open), and only then is the record cleared. Both steps are
  audit lines (`audit blind-trust retired`, `audit blind-trust
  cleared`). While any session is open, still opening, still closing,
  or broken (a close that failed), the instance stays, and the download
  refusal above holds; a failed open leaves the retire to the next
  close. A retire that cannot show the process exited (no process id, a
  failed dispose, a process that outlives the wait) counts as TIA gone:
  the `tia` gate fails until the agent restarts, since that instance may
  still hold the trust. So does one still running after
  `TIAD_RETIRE_WATCH` (`3m`), since TIA's dispose has no bound of its
  own: the gate then names the stuck retire. An instance that never
  trusted blindly is never retired.

So a deploy reads the fingerprint after loading, then closes its
session: the next deploy starts in an instance that trusts nothing and
needs no `acceptBlindTrust`. A read before loading, in the same session,
still makes that session's download accept the blind trust; read it in
a session of its own and close that first.

**Bench-proven (#789 D1 probe, read-only):** a fresh instance asked the
TLS question; the opt-in read trusted it; a read without the opt-in in
the same instance then succeeded riding on it; closing the session
retired the instance (its process exited 5.6 s after the retire began);
in the new instance, started in the same agent process 6.6 s later, a
read without the opt-in was asked the TLS question again and refused.
So TIA's trust goes with the retired instance, not only tiad's record.
Nor is it kept in a saved project: a project saved after the trusting
read, reopened in a new instance, was asked the TLS question again.
The first create after a retire took 31 s (a warm one about 6 s): a
deploy after a trusting read pays about half a minute. TIA V21 opens
one project per instance ("Another project is already open"), and tiad
holds one session at a time (§3.2), so the last session is the only one.

**Calls (no TIA):**

| Call | Body → data |
|---|---|
| `GET /v1/pins` | → `{pins: [{address, device: {order, firmware, serial, mac}, holds}]}`. `holds` names the fields the pin actually holds; an unread field is `null` |
| `POST /v1/pins/{address}` | `{device, replace, announced}` → `{address, device, holds, previous?}`. A first pin before any contact (`replace: false`), or a re-pin after a deliberate replacement or firmware update (`replace: true`, which needs an existing pin) |

The address must be a strict dotted quad in `TIAD_TARGETS`, and the call
must be announced. Every pin set or replaced, every first trust, and every
online call a pin refuses (changed, unverified or unreadable) is an audit
line with the values involved; so is the pin inventory at each start, so
a pin that vanished between runs shows. A malformed pin request (400) is
not. A pin is never deleted or changed silently.

**Storage.** One file per address in `TIAD_PINS_DIR`
(`%ProgramData%\tiad\pins`): `<address>.device`, whose first line is the
identity as JSON, followed by comment lines saying what it is, when, and
how to re-pin. `install-tiad.ps1` locks the directory like the token
(Administrators and SYSTEM only) and never wipes it, so a reinstall keeps
every pin. The agent refuses to start with the directory inside the work
dir, where the files API would reach it, and when it cannot create, list
and write it. Only a pin file that is not there means "no pin": any other
failure to read one, a missing or unreadable directory included, fails
closed, and online calls to that address are refused.
- A pin whose **content** is corrupt can be replaced through the audited
  re-pin (`replace: true`). Its audit line keeps why it was corrupt and
  its first line, bounded.
- A pin that **cannot be read** (an I/O or permission error) is never
  replaced: its identity is unknown, not wrong. Fix the access first.

Editing or deleting a pin file by hand is unaudited and not a supported
path.

### 3.9 Credentials going online (#789 stage 5 (A))

A station naut makes has access control on, with the project user
`nautilus` holding the runtime right Full access (`cpu.accessControl:
fullAccessUser`, its password `secrets.fullAccessPassword`). Once a
hardware load puts that on a CPU, TIA asks credentials every time it goes
online to it. Before this, tiad answered no, so a CPU it made locked it out
of its own compare, upload, download and verify: the lockout James's stage
5 go was conditional on.

**What tiad answers.** Each online call takes the password of the CPU's
user `nautilus`:

| Call | Where the password goes |
|---|---|
| `POST …/compare`, `…/upload`, `POST /v1/deploys/verify` | `secrets.fullAccessPassword` (the only secret they take) |
| `POST …/download` | its `secrets.fullAccessPassword`, also for the compare after the load |
| `POST …/fingerprint`, and the fingerprint read of a download or verify | nowhere: a fingerprint read never logs on (#1336, below) |

When TIA asks a project user's legitimation
(`OnlineAuthenticationConfiguration`), tiad logs on as the project user
`nautilus` with that password (`LoginUse` in core, the one rule both the
glue and tiad-fake run). It answers no, naming why, when:

- the request carries no password;
- the agent's TIA instance trusts a certificate blindly (§3.8), or this
  call trusted one: no password goes to a CPU tiad cannot verify. The
  refusal says "password not sent" and names the fix: closing every
  session retires the instance (#789 D1), and the next one logs on;
- this call answered any question no before (a certificate it does not
  trust, credentials, a question it does not know): TIA may go on after a
  no, and no password follows one;
- the connection is not secure communication, or tiad cannot read whether
  it is;
- the CPU offers no project-user legitimation, or tiad cannot read what it
  offers;
- this call answered credentials already, on any of its connections: TIA
  asking again may mean the CPU refused the password, and tiad never sends
  one twice, since a CPU may lock a user out after failed logons.

Legacy access-level passwords (`OnlinePasswordConfiguration`,
`OnlineReadAccessPassword`, which TIA's fingerprint service asks, #1336)
and anything tiad does not know still cancel.
Every answer and refusal is an audit line (`audit online-login`) naming the
call, address and user, never the password; the glue logs whether the
connection is secure and which user types the CPU offers, never the
configuration itself. A refusal fails the call as any question answered no
does: `operation_failed` for a compare, upload, read or verify, and
`outcome_unknown` inside a download, where TIA's call had begun. A download
of a station whose spec is `fullAccessUser` without the password is refused
up front (`bad_request`, nothing sent), a dry run too: the compare after it
would ask. So is a hardware load of such a station while the instance trusts
blindly, checked again on the TIA thread before the deploy record: the load
turns access control on, and the compare after it could not log on. A
software load then is not refused, since whether its CPU asks is not known
before it goes online: if it asks, the logon is refused inside TIA's call
(`outcome_unknown`). A download TIA fails after tiad logged on says the CPU
may have refused the password.

**What a blind trust costs.** The refusal after a blind trust is the safe
side, and it has a price on a CPU that asks credentials. TIA's fingerprint
service asks TLS trust on the bench ("certificate not matching"), and an
upload may. An upload asked TLS before credentials cannot do both and is
refused. There is no opt-in to send a password after a blind trust, by
decision (naut-lead, 2026-11-22): a customer who needs one is a security
call for James.

**A fingerprint read never logs on (#1336).** On the bench 1510SP with
access control on (2026-11-28), the read logged on through the project's
connection, then TIA's fingerprint service opened a connection of its own:
it asked TLS trust with no certificate shown ("certificate not matching"),
then a password-only logon, `OnlineReadAccessPassword` (an
`OnlinePasswordConfiguration`: secure communication, `SetPassword` only, no
user name). Reading through the address of the project's own connection
asked the same TLS question twice, and Openness offers no certificate to
check and no store to trust one in. Answering would send the Full access
password over a connection tiad cannot verify, which this section refuses
everywhere. So:

- a fingerprint read answers every credentials question no
  (`LoginUse.Refusing`, `FingerprintRule.LockedWhy`), before any other
  reason, and writes no password; the request's `secrets` are read and not
  used;
- a CPU tiad answered credentials for earlier in the same TIA instance
  (`InstanceLogons.AnsweredBefore`: a download, compare or verify logged
  on) has access control on: the read is refused before anything goes
  online, so a TIA that kept that logon never reaches the service. That
  holds until the instance retires, so a CPU whose access control was
  turned off since reads again once every session is closed; the refusal
  says so;
- otherwise, TIA asking credentials on the project's connection, or any
  question answered no there, stops the read before the service is
  called; either way nothing is trusted, even with the opt-in, and the
  call answers `409 fingerprint_unavailable`, naming verify, the locked
  CPU's reference;
- if the service asks a credentials question anyway (the password-only
  logon of a CPU whose anonymous user may go online, say), it is answered
  no, and the read is `fingerprint_unavailable` too; the trust it answered
  before stays recorded, as for any read that failed after its opt-in;
- the refusal holds no login, so it forgets no instance-logon evidence and
  marks nothing answered;
- a deploy's or a verify's read reports it as `fingerprintUnavailable`,
  never as `fingerprintError`.

A CPU with access control on can still show its fingerprint if a project
ever needs one: a separate read-access credential, if FW 3.1 access
control supports one, answered only to the password-only logon, so the
Full access password never crosses that connection. Not built: research
only.

**What the fakes prove, and what they do not.** Both fakes model a CPU
that asks credentials once a hardware load of a fullAccessUser station
turned its access control on, as that load left its password, and asks
again when the password is wrong. The contract suite (`Credentials`)
drives every online call through it with, without, and with a wrong
password, and with a blind trust. tiad-fake answers through the core rule,
so a mutant of it fails the suite. What only the bench can show: which
configuration type the real CPU asks, whether an upload asks through the
connection or through its own callback (`UploadPasswordConfiguration`,
which tiad still refuses), whether TIA keeps a
logon for later calls in the same instance, and how a refused password
shows (the fakes ask again;
TIA may fail going online instead, which tiad reports as a logon TIA
failed after). The glue's log lines answer these in the first window on a
CPU with access control on.

**The download's logon carries a reset.** A download's logon is made by
the agent itself, so its answer to TIA's user-management check can read
whether the download logged on (§3.5, the `logon` route). For that route
the bench window has to show five things before relying on it:
- that TIA asks credentials going online before it asks the download's
  checks;
- that TIA does not ask credentials again within the same download after
  a hardware load restarts the CPU, which tiad would refuse as
  `AskedAgain`;
- that the logon works when the project being loaded does not hold the
  user, as in the restore of the as-found project;
- that TIA reaching the download's checks after tiad's logon means the CPU
  took it (a refused password asks again or fails going online, on the
  fakes and, by TIA's dialogs, on a real CPU);
- whether TIA asks credentials in every download on an instance that
  logged on to the CPU earlier, and whether it asks them before the
  download's checks. If it does not, the `logon` route gives way to
  `instance-logon` (§3.5), which needs an equal compare that logged on
  in the same instance. The guard that refuses the off routes on a CPU
  that asked credentials in the download sees nothing then, so tiad also
  refuses them on any CPU it answered credentials for earlier in the
  instance. A logon kept from outside tiad's knowledge (another tool on
  the same TIA, which the agent does not share) stays out of reach. The
  window restarts the agent before every load (tiad retires an instance
  by itself only after a blind trust), so a load never rides on an
  earlier logon unless it falls back to `instance-logon` on purpose.

The window's stop criteria cover each: an `outcome_unknown` naming
credentials or `user-management` stops it.

**Not covered yet.** Changing the user's password (rotation): the
download that loads a new password needs the old one to go online and the
new one for the compare after it, and a request carries one. With the new
password, as the apply that set it was given, the download is refused going
online (`outcome_unknown`, nothing loaded by TIA's account); with the old
one it loads and then ends `outcome_unknown` at the compare, the CPU holding
the new password. A rotation needs a request that carries both.

## 4. Online plane

| | Web API | OPC UA | Classic S7 (PUT/GET) |
|---|---|---|---|
| Licence | none | per CPU | none |
| Optimized DBs, by symbol | yes | yes | no |
| Push | no; polling | subscriptions | no |
| Force | no | no | no |
| Bench FW 3.1 | Browse/Read/Write (≥ 2.8), operating mode (≥ 2.9). Per the 11/2023 manual: `DiagnosticBuffer.Browse` and `Alarms.Browse` from 3.1, of `Modules.*` only `DownloadServiceData`; `Api.GetMethods` on the bench settles it | with a licence | yes |
| Role | **primary** | where the licence already exists; reuse the `opcua-client` driver | S7-300/400 and classic S7-1200, later |

Web API limits to design for:

- A request body of at most 128 kB on FW ≥ 3.1. The client splits batches.
- A token that expires after 120 s idle, so the client sends keep-alives.
- About 50 sessions on a 1510-class CPU.

The current Web Server manual covers FW ≥ 4.1, so the bench needs the
earlier edition for 3.1.

**Device state (P4)** comes from a generated diagnostic block that calls
`DeviceStates` and `ModuleStates` for the IO system into a DB. The Web API
reads that DB: connected, module difference, failed. This works on any
firmware.

Every cycle, the generated bench program also:

- copies the device's input bytes into a DB;
- copies a DB member to the device's output address.

Web API writes therefore never touch `%Q` directly. The CPU's operating
mode (RUN/STOP) comes from `Plc.ReadOperatingMode`.

**The diagnostic buffer** (#789 stage 5 (A) step 3) is read with
`DiagnosticBuffer.Browse` (FW ≥ 3.1 per the manual, not on R/H CPUs),
which needs `read_diagnostics`, the spec's `diagnostics` right.
`naut siemens diag` prints it (`--status` for the entry count and last
change only, `--json`, `--long`), and logs its session out on every path.
A refusal for a missing right or an older firmware names the fix.
- The client sends `language` and `count` only. `count: 0` is sent as it
  is, since it means "status only" and leaving it out means 50. No
  `filters`: the manual's table names it `filters` and its example
  `entries`, so every read takes all three texts until the bench settles
  the key.
- Entries are kept in the CPU's order and time stamps as the CPU's text
  (`Time()` parses one), so one odd entry does not lose the read.
- Per manual, fake-verified only. The first access-control bench window
  checks: that `WebAllowDiagnostics` grants `read_diagnostics`, the
  `filters` key, the entry order, and the answer for a language the
  project does not hold.

**Serve's binding set (#789 A1).** With `--project` and no `--root`,
`naut siemens serve` binds what siemens/writer generates for the project:
`Output.Roots` for the blocks, `Output.Symbol` as the names it keeps (so
the writer's bookkeeping, `<prefix><timer>_last`, stays out). A download
can change the layout under a running serve, and the runtime's tag set is
fixed when it is built, so the facade holds a replaceable binding set
(driver, runtime, server). Every 15 s, and 2 s after a read or write finds
a name gone or retyped, it reads the project and browses the CPU again; a
different set stops the running one (its audit upkeep flushes first, so two
servers never share the journal), builds the new one, and ends open
`/api/stream` requests so clients reconnect. A failed or empty browse keeps
the running set. Every write first browses the binding's parent (the
children browse discovery uses; a `var`-mode browse has not run on a CPU)
and fails closed: gone, unreadable, unbindable or retyped is refused
naming the fix (a retype can change what a number means, counts to
percent, while the client still shows the old binding); the refusal asks
for a re-discovery, and a retry after it writes the new type. TIME reads as ms (a
number, or an IEC literal); TIME writes are refused until the bench
measures the JSON the CPU takes. A differing browse is adopted only when it reached every member and a
second browse a settle later finds the same set (a CPU mid-download can
answer half loaded); writes in flight finish before a swap; a kick that found nothing changed holds further kicks
off for 30 s; requests during the swap get 503 with Retry-After. Serve
passes no users file, so there are no browser sessions to lose at a swap;
wiring one in would need the sessions carried across sets. Each set's
server keeps its own in-memory audit ring, so `GET /api/audit` starts
empty after a re-binding, as after a restart (follow-up: share the ring
and the auditor's backlog across sets before `Options.Audit` is set for
serve). If a re-binding fails and so does rebuilding the last set, Run
returns an error and serve exits 1.

**An empty DB answers 202.** The bench S7-1500 answers a children browse
of an instance DB with no members (a program without statics) with "not
a structure" (202). A root's 202 is an empty block only when the writer
declares nothing in it (`Output.Declares`, `Root.Empty`); otherwise it is a
mismatch (the CPU runs an older download): nothing is bound from it, a
note says to deploy, and a re-discovery counts it as a partial browse. A
DB that does not exist (200) stays an error. A member listed as a
structure with no children (an FB instance or struct with no members)
that answers 202 is empty too, not a failed browse. Re-discovery is
gated on the CPU's mode (`Plc.ReadOperatingMode`): it waits while the
CPU is not in RUN, because a layout-changing download stops the CPU and
loads the blocks one by one (on the bench a re-discovery mid-download
bound a half-loaded layout and corrected it 30 s later); a mode that
cannot be read leaves it ungated.

**Serve's frame and meta (#789 A1b).** For a project, serve streams what
`naut run` streams for it. The manifest tags are runtime tags. The
bindings below a program's root are polled but are not runtime tags: they
reach the frame's `locals` through `server.Options.Fronted` (a server
seam for a controller the server fronts but does not run), keyed by bare
name with an instance or struct nested. The programs merge in
`runtime.AllLocals` order (other tasks first, the main task last).
`/api/meta`'s tag and local types come from the runtime `naut run` would
build for the project (`project.Load` + `runtime.New`, not started),
rebuilt at each reload and compared by content, so an equal program is no
re-binding. Locals carry no quality, as under `naut run`. Without a
project (`--root` alone) serve reports no types.

**The station spec sets the CPU-side config:** the web server, a web user
with read/write rights, the protection level, and Web API visibility on
generated members.

## 5. Verification and kill criteria

Copied from [logix-authoring.md](logix-authoring.md) §5 and §7a.

**Verification:**
- `naut check --target siemens` and the writer share one rule table.
- Golden SCL snapshots are seeded from real exported SCL, never only from
  what we expect TIA to accept.
- Every writer PR is compiled in TIA once a runner with tiad exists.
- Behavioural equivalence: the same `_test.yaml` scenarios run on nautilus
  and on the CPU.
- Every download is followed by an online compare.

**Stop if:**
- any step needs the TIA GUI;
- generated blocks cannot be loaded in RUN for a logic-only change;
- the licence terms forbid headless use.

**Re-scope if:**
- edit-to-running takes more than 30 s (median of 20);
- generate + compile + download takes more than 2 min;
- errors surface at TIA compile instead of at check time;
- the passing subset cannot express a real program.

## 6. Packages

| Package | Role |
|---|---|
| `siemens/station` | The manifest form of a station spec and every station rule, stdlib only, so `internal/project` holds it without importing the agent client. `naut check` reports its problems; loading never fails on them |
| `siemens/tiad` | Go client for tiad: the station spec and its validation, the download rule (`Resolve`), the sandbox rule (`CleanPath`). `tiadtest` is an in-memory fake agent that enforces §3.2–§3.5 and is the executable half of this contract |
| `siemens/webapi` | Go Web API client |
| `siemens/writer` | nautilus → SCL, tag tables, station spec |
| `siemens/facade` | `naut siemens serve` |
| `tools/tiad` | The C# agent and its installer |
| `cmd/naut/siemens*.go` | `naut siemens agent probe`, `deploy`, `serve`, `diag` |

`siemens/*` follows the driver rule on the map, enforced by
`internal/contextmap`: `siemens/tiad`, `siemens/webapi`, `siemens/writer`
and `siemens/importer` never import `runtime`, `server`, `alarm`,
`acceptance`, `internal/project`, `internal/lsp` or the CLI. The exception
is `siemens/facade`, which is an application layer, as `logix/facade` is.
The CLI hands the writer what it needs from the manifest.

## 7. Order

1. **S1, read-only (done 2026-11-17).**
   - The S7 identity read confirmed the CPU and FW 3.1.3.
   - The web server is off (80/443 closed), and OPC UA and SNMP don't answer.
   - The Web API checks therefore move to S2b.
2. **S2a, the first TIA session, read-only towards the CPU.** Two steps,
   each OK'd first.
   - **A, TIA starts, no CPU contact:** reinstall without `-NoTia`; diff
     the licence manager's and ProgramData's state across the first start;
     show the allowlist entry spares the consent prompt; Openness thread
     affinity; create a project with the bench CPU's spec offline (the
     attribute names are checked and logged); compile; export twice and
     diff; list the PC interfaces; observe one GSDML install through TIA's
     own UI, to find the route Openness lacks.
   - **B, read-only towards the CPU:** probe; upload from the CPU into a
     fresh project; export everything (SCL, SimaticML, station) twice and
     diff the two exports (determinism); learn the rack modules and the
     protection level.
3. **S2b, the regenerate loop on the bench** (naut-lead told first).
   - The station spec is the uploaded modules plus the web server and a
     user, with a minimal SCL program.
   - compile → dry run → download → compare.
   - Then the Web API checks run (`Api.Version`, `Api.GetMethods`).
   - First, before any dry run: does TIA always make at least one
     pre-download callback, does a configuration's parent list them all,
     and does a cancel load nothing (§3.5)?
   - Also in S2b: does the trial start headless on a clone's first TIA
     start?
4. **S3, the adoption spike (§2a).**
   - Import the SCL blocks of a legacy-style project and edit one.
   - Download only that block, in RUN.
   - Show with the online compare that everything else is untouched.
   - Watch live values in the extension.
   - Count blocks by language.
5. **Then:**
   - writer breadth (SFC) and serve polish;
   - the override force layer (D4);
   - the LAD reader/writer sized by S3.

**What the CPU runs: one archive per deploy (decided 2026-11-21, #789).**
TIA's compare cannot say that a CPU runs what is in git by rebuilding from
source. The offline probes on #789 showed this:
- Two builds of the same SCL compare *different*. The blocks differ only in
  their time stamps.
- A copy of the compiled block compares *identical*.
- An XML import gets new time stamps, so it compares *different*.

So:
- **Archive every deploy.** Each successful download archives the session
  project (`.zap`, content-addressed). It journals the git commit, the
  source hash, TIA's build and version, the archive's hash, and the
  `DownloadId` read after the load.
- **Checking a git commit.** To check that the CPU runs a commit, tiad
  follows the commit to its deploy record. It opens that archive and runs
  `CompareToOnline`, which must come back equal.
- **Changes made outside nautilus.** A compare against the last deploy's
  archive that comes back different means the CPU was changed outside
  nautilus. That raises an alarm.
- **Fallback.** Master copies of the compiled blocks are the fallback, only
  if the archive route hits a wall.

**Built (D1a):** the archive per deploy, the journal, the fingerprint
after the load and `GET /v1/deploys` (§3.5, "The deploy record").

**Built (D1b):** `POST /v1/deploys/verify` (§3.5, "Verifying a deploy").
It opens a copy of a deploy's archive and compares it online. An archive
whose sha256 differs from its journal line is *broken*, never equal. A
record whose archived CPU is at another address is refused before going
online. The latest loaded deploy that compares different is
`changedOutside`; a changed `DownloadId` or `Hardware` is reported beside
it.

**Proven (D7):** on the bench 1510SP, a deploy's archive, retrieved
later, compares equal to the CPU it was loaded into. The #789 D7 window
(2026-11-22 UTC) archived and loaded a deploy, retrieved the archive into
the work dir and compared it equal after a station PUT. A read-only run of
`POST /v1/deploys/verify` on that deploy, with tiad at #1191, then
answered `equal` from the deploys dir, with no station PUT and no compile:
`latest` was that deploy, `changedOutside` false, and with the fingerprint
read `downloadIdSame` and `hardwareSame` true. The blind trust of that read
was retired when the verify's session closed. Openness compares hardware
only in-project, so the hardware question on #789 still stands beside it:
the fingerprint's `Hardware` item is the only hardware evidence a verify
gives.

**Code that doesn't need the image,** in order:
1. the Web API client;
2. `target: siemens`;
3. the writer's first subset;
4. the SCL importer;
5. the tiad C# source;
6. the serve facade.

**Built:** the SCL reader, `siemens/scl` (slice 2 of the pull from the CPU).
It reads a block's SimaticML export, or the writer's SCL source, into
declarations and statements, and `Diff` says whether two blocks are the same.
What it does not know is an error that names the block and the line, never
left out. Its fixtures are TIA V21's own exports of every writer golden
(`siemens/scl/testdata/README.md`).

## 8. Decisions (2026-11-17)

| | Decision |
|---|---|
| D1 | The trial licence. The TIA VM is recreated from the golden image, so tiad is stateless across clones (§3.1) |
| D2 | No SIMATIC AX |
| D3 | SCL only in v1; nautilus shows the ladder (§1, §2a) |
| D4 | Write-only first, then the opt-in override layer for I/O-bound tags. Forcing is required, so it is on the roadmap. The CPU's FORCE LED stays dark under it, and the docs must say so |
| D5 | Adoption early: S3 follows the first bench download (§2a, §7) |
| D6 | The read-only S1 probe is approved. Anything that is not read-only is announced to naut-lead first |
| D7 | (2026-11-21) What the CPU runs is proven against the archived project of the deploy, never against a rebuild from source (§7, #789) |
