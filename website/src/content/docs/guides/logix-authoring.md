---
title: Authoring for Logix (experimental)
description: Write Allen-Bradley logic in nautilus — ladder or structured text, in git, tested on the nautilus runtime — and deploy it to a ControlLogix or CompactLogix controller, with Studio 5000 running headless as compiler and loader.
---

:::caution[Experimental]
The Logix target is a proof of concept. The language features it relies on
(`{ y := expr }`, bit access, arrays of instances, `dialect:`, `alias:`)
are ordinary nautilus features, but the writer, `naut logix deploy`,
`naut check --target logix` and `naut test --target logix` may change
shape between releases. It has been verified against one controller
family at one firmware revision (v38, on FactoryTalk Logix Echo). Read
[What it does not do yet](#what-it-does-not-do-yet) before pointing it at
a controller that matters.
:::

> **Keep the hardware. Ditch the IDE.**

The [Allen-Bradley Logix guide](/guides/logix/) keeps Logix as the program
of record and builds the software engineering around it. This guide is the
other direction: **nautilus is where the logic is written**, and the
controller runs what nautilus generated.

- Logic is written, reviewed, diffed and tested in VS Code as nautilus
  source in git.
- Studio 5000 runs **headless behind `logixd`** as compiler, importer and
  loader. Nobody opens it to work; opening it is only ever a way to confirm
  the controller holds what the repo says.
- Live values, set-value and the rung overlay come from the running
  controller over EtherNet/IP the whole time.

## What you need

- `naut` on your machine, any OS.
- For deploying: a [`logixd` agent](/guides/logix/#half-two-driving-a-project--the-logixd-agent)
  on a Windows machine with a licensed Studio 5000 (v37 or later for
  builds), and a controller it can reach through FactoryTalk Linx.
- Nothing else for writing, checking and testing: those are pure Go.

## A project with a Logix target

A Logix project is an ordinary nautilus project with a `target: logix`
section in `nautilus.yaml`:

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

The manifest's tags that the program names become controller-scope Logix
tags, with their initial values and descriptions. The `VAR_EXTERNAL` block
is optional: every program sees the project's tags without declaring them
([the tag model](/guides/tag-model/)), and a ladder or ST program that names
one undeclared gets its controller tag all the same, typed from the
manifest. A tag no program names is not written, unless `target.logix`
sets `all-tags: true` (an imported project does): then every manifest
tag with a type (its `type:`, or the one its `init:` implies) is a
controller tag, named or not, except one whose type the target does not
carry (a `LINT`), which is left out, and the write names it
(`logix/tag-not-written`). A string tag's value is written;
one the tag cannot carry (longer than its type, not ASCII), or a
structure tag whose string member has a value, is refused by name, named
or not, never left out with its value lost. A manifest tag with no
`role:` stops `naut logix deploy` and `naut logix write` with an error
naming the tag, as it stops the runtime. A program's `VAR` become
program tags. The task
becomes a periodic Logix task at the task's scan rate, the program a Logix
program, and the rungs its `MainRoutine`. `program`, `routine` and `task`
under `target.logix` rename them.

The other `target.logix` keys: `slot` (processor slot, default 0), `port`
(EtherNet/IP port, default 44818) and `agent` (the logixd URL;
`NAUTILUS_LOGIXD_URL` overrides it). The logixd token is never in the
manifest: set `NAUTILUS_LOGIXD_TOKEN`.

`side.heartbeat` asks the writer for a second Logix program, `Nautilus`,
scheduled after yours, that counts task scans in the named DINT. It never
touches your routine; `naut test --target logix` waits on it.

## What the target accepts

The Logix target takes **one task running one ladder (`.ld`) or
structured text (`.st`) program**, plus the libraries it uses. An FBD
program (`.fbd`) is written routine by routine: as an online edit of the
routine, or as a download built on the controller's own project (see
below). SFC is not in the subset yet.

| nautilus | on the controller |
|---|---|
| contacts `X` `/X`, branches `[ a \| b ]` | `XIC` `XIO`, `[ , ]`, nesting kept |
| coils `( X )` `( S X )` `( R X )`, at the right end, mid-rung or in a branch leg | `OTE` `OTL` `OTU`, where the coil sits |
| edges `+X` `-X`, edge coils `( P X )` `( N X )` | `ONS` `OSF` with generated storage bits, `rt_<rung>_X` and `ft_<rung>_X`, named after the rung, or after the rung a header's `(* @logix edge-rung <rung> *)` names (an import writes it so the bits keep the export's names); an edge coil mid-rung or in a leg is `OSR` `OSF`, which pass the power on as the coil does. Likewise the enable helper bit of a block call behind a condition, `en_<rung>_<inst>`, is named after the rung, or after the rung a header's `(* @logix en-rung <rung> *)` names |
| `a b inst:R_TRIG() …` with `(* @logix ONS inst=st *)` on the rung's header | `XIC(a)XIC(b)ONS(st)…`: a one-shot of the rung's whole condition, on the storage bit the header names. `inst` is nautilus's alone and has no tag on the controller |
| compares `GT GE LT LE EQ NE` | the compare instructions; an expression operand becomes `CMP` |
| `{ y := expr }` | `MOVE`, `ADD`, `SUB`, `MUL` or `DIV` for one operation on plain operands, `ABS` for `ABS(x)`, and `CPT` for anything else: `MOD`, unary `-`, `SQRT` (as `SQR`), `**` or `EXPT`, and nested expressions. An imported box that was another instruction [says so](#the-instruction-a-box-was) |
| `t:TON` `t:TOF`, `c:CTU` | ladder: `TON` `TOF` `CTU` on `TIMER` / `COUNTER` tags. ST: `TONR(t)` (with `t.Reset := NOT IN`, so it clears when `IN` drops, as a TON does), `TOFR(t)` and `CTUD(c)` on `FBD_TIMER` / `FBD_COUNTER` tags; a CTU's `R :=` is `c.Reset`, and because a reset clears CTUD's edge memory, a `CU` still on when the reset drops is counted by an extra `CTUD(c)` call with `.Reset` off, then counted back down by `.CDEnable`, so it is not counted again, as in nautilus. Between those two calls an HMI, a MSG or another task can read `c.ACC` 1 (and `c.DN` 1 with `PV` <= 1), and `c.CD` reads 1 from then until the next call with `R`. A program that writes `c.CU` outside a call is refused (`logix/fb-pin`) where a call resets the counter or it is a `VAR_EXTERNAL` (another program may reset it): pass `CU` in the call. Both: `t.Q`→`t.DN`, `t.ET`→`t.ACC`, `c.CV`→`c.ACC`. A Logix timer or counter keeps one preset, so two ladder calls of one instance that give it different presets are refused (a literal and a tag count as two); ST writes `.PRE` before each call, so there each call keeps its own |
| `t:TONR` (with `dialect: logix`) | ladder: a `TON` with a `RES(t)` rung ahead of it, or, where the timer's declaration has `@logix reset: after` (what an import puts there for a `TON` followed by `XIC(t.DN)RES(t)`, the self-resetting timer), the `RES` rung right after the `TON`'s rung, with `Reset := t.Q` and no rung but the `TON`'s own, after the call, reading `t`; ST: `TONR(t);` on an `FBD_TIMER` |
| `c:CTU(PV := n, R := r)` | ladder: the `CTU`, then a rung of its own right after the counter's rung, ahead of what continues it: `XIC(r)CLR(c.ACC)OTU(c.DN)`, which leaves the count-up bit alone, as nautilus's `R` does (a `RES` clears it too, so an input still on would count once more after the reset); `XIC(r)RES(c)` where the counter's declaration has `@logix reset: RES` |
| `FIRST_SCAN()`, `/FIRST_SCAN()` | `XIC(S:FS)`, `XIO(S:FS)`; `S:FS` in ST |
| `clk:LOCAL_TIME()`, `clk.SECOND` | `GSV(WallClockTime,,LocalDateTime,clk[0])` into a `DINT[7]`, `clk[5]` |
| `sc:SET_CLOCK(YEAR := x[0], … MICROSECOND := x[6])` | `SSV(WallClockTime,,LocalDateTime,x[0])`, the rung's condition as the SSV's; refused when the program binds or reads `sc.ERR` (an SSV has no error output) or the seven are not one run `x[k..k+6]` |
| `Word.3` | bit 3 of the word, as Logix spells it |
| `Timers : ARRAY [0..3] OF TON` | one `TIMER[4]` tag |
| BOOL, SINT, INT, DINT, REAL, LREAL | the same types |
| `TIME` | a DINT of milliseconds: a variable where it feeds a preset, a member of a `STRUCT` wherever it is used (its start value and `init:` become milliseconds, a `T#` literal it is compared with too, and `PT := v.Travel` is `MOVE(v.Travel,t.PRE)`). An import of the controller cannot tell such a `DINT` was a `TIME` and declares it `DINT` |
| `t:TON(PT := TO_TIME(ms))`, `ms` a DINT | `MOVE(ms,t.PRE)` ahead of the timer's rung: a preset the logic computes, in milliseconds as `.PRE` is |
| STRUCT types in a library | UDTs |
| enumerations (`TYPE Mode : (Idle := 1, Run := 10);`) | `DINT` tags; a member (`Run`, `Mode#Run`) is its value, `10` — Logix has no enumerated type |
| user FUNCTION_BLOCKs (ladder or ST) | Add-On Instructions; a parameter's declared initial value is its default, and an input a call leaves out keeps its value ([what a call passes](#what-a-call-of-a-block-passes)). The blocks a block is built on, and the types only it uses, are written with it |
| `PID` | an Add-On Instruction `NT_PID`, nautilus's own PID in ST ([below](#pid)). Called from ST only; a global instance and an array are not translated yet |
| an instance's initializer, `s : Scaler := (RawMax := 27648.0)` | the Add-On Instruction tag's data: every input and output, from the initializer, else the block's declared value, else zero. A download writes it and still keeps a running tag's values ([below](#what-a-download-does-with-tag-values)); an online edit never writes it over a tag the controller has |
| a global instance, `VAR_EXTERNAL Mix1 : Scaler` (its `init:` in the manifest) | a controller-scoped Add-On Instruction tag with that data; a global `TON`, `TOF` or `CTU` is a controller-scoped timer or counter (a global timer's `init:` is `PT`, `ET`, `IN` and `Q`, written as its `PRE`, `ACC`, `EN` and `DN`, with `TT` = `IN` and not `Q`; whole milliseconds or a TIME literal, 0 to 2147483647. A download writes it; an online edit never touches values) |
| ladder `rd:READ(ID := 'line2', VAR_1 := 'Remote', RD_1 := Local)`, `WRITE` likewise with `SD_1` | `MSG(rd)` on a `MESSAGE` tag of type CIP Data Table Read / Write, its path from the `cip` channel `line2` (`2, host[, 1, slot]`); `rd.NDR`/`DONE`→`rd.DN`, `rd.ERROR`→`rd.ER`, `rd.STATUS`→`rd.ERR`. Written back from an import and checked by round trip; not yet run on a controller |
| ST: assignments, IF, CASE, FOR, WHILE, REPEAT, EXIT, operators, maths | Logix ST, close to as written |
| ST conversions (`DINT_TO_INT`, `INT_TO_REAL`, `BOOL_TO_DINT`, `TRUNC_DINT`, …) | Logix that computes the same result: a narrowing wraps in integer arithmetic, an integer meets REAL as `(v * 1.0)` where it would otherwise divide as integers, a BOOL becomes a number through an `IF`, `REAL_TO_DINT(r)` as the whole right-hand side into a DINT is a plain store (the controller rounds halves to even, as nautilus does) |

One difference in how a controller runs it: when the controller goes
to Run, its prescan sets the storage bit of every `ONS` and `OSR`. So
an edge whose input is already TRUE at that moment does not fire on the
first scan, where nautilus's edge (`+X`, `( P X )`, R_TRIG) does, as IEC
61131-3 has it. After the first scan the two agree.

An import writes `inst:R_TRIG()` for an `ONS` behind more than one contact,
named from the storage bit (`Os1_trig`). It has the same first-scan
difference: where the whole condition is already TRUE when the controller
goes to Run, nautilus fires once and the controller does not. The rung is
imported this way only when the writer gives it back exactly as the
controller has it; otherwise it keeps its Logix text, and the import says why.

The language features in that table are documented with the rest of the
language: [the assignment element, bit access, arrays of instances and
dialects](https://github.com/joyautomation/nautilus/blob/main/docs/functions.md).

### What a call of a block passes

A Logix call, in ladder or ST, has an operand for each Required input, each
Required output and every InOut, in the order the block declares them, and
none for any other parameter (measured on v38 builds). A `VAR_INPUT` is
Required and a `VAR_OUTPUT` is not, unless `@logix required:`
[says otherwise](#attributes-on-members-parameters-and-blocks-logix). So a
ladder call

- passes the instance's own parameter for a Required input it leaves out,
  which keeps its value;
- must name one tag for a Required output (`Total => n`): the call stores it.
  Any other `=>` is a copy rung after the call. The controller skips the call
  of a block whose `ENO` is marked `@logix enable-out: true` while the
  condition ahead of it is false. The copy rung then leaves its target alone,
  as nautilus does: it reads the call's own `EnableIn`,
  `XIC(p1.EnableIn)MOVE(p1.Total,n)`, and a BOOL target holds itself,
  `[XIC(p1.EnableIn) XIC(p1.Done) ,XIO(p1.EnableIn) XIC(d) ]OTE(d)`. An import
  reads both back as the `=>`, unless the call's own rung reads the target
  later. The copy rungs run after the whole rung, so a call with such an `=>`
  cannot share its rung with a later call of the same instance or with a
  `( RETURN )`. The same holds for any `=>` of a timer or counter.
  `naut check --target logix` refuses both by name;
- cannot bind an input that is not Required. `naut check --target logix`
  refuses it by name. Set the input on a rung ahead of the call,
  `{ m.N := 7 }`, or with a coil for a BOOL, `Go ( m.NB )`, or mark it
  required;
- needs a Required BOOL input (or none free) for the rung's power. Power that
  would land on one that is not Required is refused too; bind that input to
  itself, `NB := m.NB`, to leave it at its own value.

### Strings

A `STRING` is a Logix `STRING`. A string type of the project's own
length, which `naut logix import` writes as an alias of `STRING` with its
length in a pragma, is written back as that type:

```iec
TYPE
  STRING12 : STRING; (* @logix STRING 12 *)
END_TYPE
```

A string tag's initial value is written, at program and controller
scope, in a ladder or ST program or from the tag file's `init:` (quoted
text there; a number or a date is refused). A ladder declaration takes a
`'…'` literal only. An ST declaration takes anything that folds to text
(a `"…"` literal, a named constant, `CONCAT` of literals,
`INT_TO_STRING(5)`). An FBD program's string initial value is not
written yet. The text is printable ASCII, a carriage return or a line
feed, no longer than its type (82 for `STRING`, n for `STRING n`); anything else is refused by
name, and the import notes such a value. In nautilus source `$N` and `$L`
are a line feed and `$R` a carriage return; the writer sends `$R` and
`$L`. Logix's own `$N` is a carriage return and a line feed (measured on
an emulator), and the import reads it so. An empty value writes the tag
with no data, which Logix reads as empty. The writer sends the value in Logix's
String form, the form Studio keeps on a full download and on a partial
import (measured on an emulator, #1842). An Add-On
Instruction's string local and a structure's string member still start
empty (their initial value is refused), an Add-On Instruction takes a
string only as `VAR_IN_OUT`, and an array of strings is not in the
subset yet. In ST, the string functions are
written as the Logix instructions, and only in the form those take:

| nautilus | Logix |
|---|---|
| `d := CONCAT(a, b);` | `CONCAT(a, b, d);` |
| `d := CONCAT(d, b);` (append) | `CONCAT(d, b, d);` |
| `d := DINT_TO_STRING(n);` | `DTOS(n, d);` |
| `n := STRING_TO_DINT(s);` (`STRING_TO_INT` into an `INT`) | `STOD(s, n);` |
| `r := STRING_TO_REAL(s);` | `STOR(s, r);` |
| `LEN(s)` | `s.LEN` |
| `a = b`, `a <> b` (one string type) | as written |
| `a := b;` (one string type) | `COP(b, a, 1);` |

Each operand is a tag, member or element (not a literal), and the call is
the whole right-hand side; a call nested in an expression is refused,
because the writer makes no temporary tag for it (#1846). `MID`,
`INSERT`, `DELETE`, `FIND` and `RTOS` are refused until they are measured
on a controller, and so are string literals, a copy from one string
type into another (a `COP` copies the destination's size), an ordering
compare of strings (`<`, `>`, `<=`, `>=`) or a compare across string
types, and a `CONCAT` whose destination is its second operand or both
(its first, the append form, is written and warned: written back, it is
the instruction the controller already runs). On a rung, a
string is copied as a structure is, and a string's `LEN` or `DATA` is not
in the subset. What the controller does with text that is not a number,
or a result longer than its destination, has not been measured on a
controller (nautilus faults the scan on the first and keeps the whole
result on the second), so each instruction warns `logix/string-unmeasured`
once per write, in `naut check` too, naming the block and its line when
the call is in one; an `@allow` in that block's source switches it off
(#1842). An online edit of a routine that uses a string type is not
measured on a controller either.

Most string code an existing project has will still be refused for now:
a string literal assigned (`s := 'text';`), a `COP` written in ST, and an
operand that is not a tag (`DTOS(s.LEN, d)`) each need a tag of their
own or wait on #1846.

### Rejected at check time, by name

What the target cannot express is a `naut check` diagnostic that names the
construct and, where Logix has one, the alternative, before anything is
written, never a surprise at download. A few constructs have no Logix
alternative to name (`WSTRING`, a type that contains itself), and a
binding the compiler cannot read is reported as the compiler reports it:

```text
MainProgram.ld:11:1: logix target: pulse: type TP is not in the Logix v1 subset;
  its IEC load/reset semantics differ from the Logix instruction; ... [logix/type]
MainProgram.ld:18:1: logix target: pulse:TP: not in the Logix v1 subset; ...
  the v1 blocks are TON, TOF and CTU (and TONR with dialect: logix) [logix/fb]
```

A project with a `target: logix` section gets these without asking: in
the editor as you type, once the file compiles (not in the browser
playground, whose download leaves the L5X writer out), and from
`naut check`;
`naut check --target logix` asks for them on any project. Each carries a
stable rule ID, which the editor's Problems panel shows beside the
message:

| Rule | What it enforces |
|---|---|
| `logix/type` | the types in the table above; an AOI takes structures, arrays and another AOI's instance only as `VAR_IN_OUT` |
| `logix/fb` | no `TP`, `CTD`, `CTUD`, `R_TRIG`/`F_TRIG` instances (IEC and Logix semantics differ), except an `R_TRIG` whose storage bit the rung's header names (`logix/ons-storage`) |
| `logix/fb-pin` | timers bind `PT` (TONR also `Reset`), counters `PV` and `R`; the rung's power drives `IN`; in an ST call to a user block, an input bound to an expression is stored into the instance's parameter ahead of the call (`p.x := a + b; Block(p, p.x);`), so no value of that call may read the parameter |
| `logix/fb-no-output` | a rung must not end on a call of a user block with no `VAR_OUTPUT` (the Logix build wants an output instruction at the right rail); give the block a `VAR_OUTPUT`, which can stay unwired, or put a coil after the call |
| `logix/verbatim-operands` | a rung kept as Logix text (`@logix verbatim`) names exactly its `operands`: the tags its text names are those, each a declared variable, and no rack point |
| `logix/fbd` | an FBD construct a Logix FBD routine has a form for (no output binding or `ENO`, an instance called once, a block Logix FBD has), and a drawing the writer can give back (`@logix-merged`, `@own-boxes`) |
| `logix/function-block` | user FUNCTIONs have no Logix form (inline them); an AOI cannot reach a controller tag |
| `logix/var-section` | a program takes no parameters: only `VAR` and `VAR_EXTERNAL` |
| `logix/time` | a `TIME` variable only where it feeds a preset |
| `logix/preset` | a preset is a literal, a declared variable, or `TO_TIME` of an integer variable (milliseconds) |
| `logix/reset` | a counter reset is a plain BOOL reference |
| `logix/block-position` | a `TOF` or `CTU` sits on the rung itself, not inside a branch |
| `logix/array-shape` | arrays start at 0, are one-dimensional; BOOL arrays are a multiple of 32 |
| `logix/array-init` | no array initializers |
| `logix/init` | an initial value is a literal the tag can carry; an instance's initializer names the block's inputs and outputs, each with a literal of its type |
| `logix/global-instance` | a global `READ`/`WRITE` instance: a message is a tag of the program that sends it |
| `logix/name` | at most 40 characters, no consecutive or trailing underscores, judged on the name the controller gets: a program tag `Line_Speed` of program `Line` is `Speed` there, and `Retain_` is `Retain` ([names that are keywords](#names-that-are-iec-keywords)); no name made of a Logix operator or literal (`mod_`, `true_`) but a type's member, none of the 25 words Logix refuses for a tag, type, block, parameter or local (`if_`, `return_`, [names that are keywords](#names-that-are-iec-keywords)), no type or block called like one of Logix's own (`Int_`, `For_`, `Timer`), and no two tags that are one on the controller (`retain_` beside `retain`); a generated storage bit (`rt_<rung>_<tag>`) is never shared by two instructions |
| `logix/fn` | function contacts are the compares |
| `logix/operand` | a compare operand is a reference, a literal, or an expression `CMP` can spell |
| `logix/coil-edge` | an edge coil at the rung's right end may share it with other coils (plain, set, reset, edge) behind a condition, but not with `( RETURN )` and not with a second coil there on its own tag; an edge coil with no condition ahead of it is refused beside other coils |
| `logix/ons-storage` | a rung header's `@logix ONS x=st`, which an import writes for each one-shot (`ONS`), names the storage bit of an edge the writer writes as an `ONS`: `+x` or `-x` at the head of the rung or of a branch leg the rail feeds, or a lone `( P x )` at the rung's end. With `@logix ONS inst=st` it is the storage bit of `inst:R_TRIG()`, a one-shot of the rung's whole condition: on the rung itself (not in a leg), no pin bound, behind a condition and ahead of an output, the only one-shot on the rung, no block of your own called behind it, and `inst` named nowhere else. `st` is a `BOOL` (or a bit) that nothing else in the program or block names, nor, for a project tag, any other program file (`naut check` reads them all) or an alias, not even a contact or an index (`Tab[st's word]`), and no other one-shot uses. In a block, `st` is a `VAR` of the block, never a parameter a caller writes. Every edge on a tag that a marker names is of one kind (`+x`, `-x` or `( P x )`), whether a marker is left for it or not: only their order matches the markers to their edges |
| `logix/rung-order` | nothing later on a rung than a call names the target of its output copy (`Out => t`, copied on a rung after the rung) or stores into the output it copies; nothing earlier on a rung writes, or copies, what a preset, a reset or an edge's one-shot the writer sets ahead of the rung reads, and nothing ahead of a block reads what such a rung sets (`GT(k.PV, 2) k:CTU(PV := D)`); a counter's reset, on the rung right after the counter's, reads nothing its call or a call's copy ahead of it writes (`R := k.Q`). The way out: read the block's own member there, or move the read or the write to a rung of its own |
| `logix/coil-position` | a coil mid-rung or in a branch leg is not ahead of an Add-On Instruction call, nor on a tag a helper rung names (an edge contact's one-shot, a counter reset, an output copy), which runs before or after the rung |
| `logix/rail` | a rung, and every leg of a branch at its right end, ends in a coil, a block or an assignment: Logix builds no rung with a contact or a compare at the right rail |
| `logix/member` | member access only into timers, counters, user blocks and STRUCTs |
| `logix/st` | no `RETURN`, `CONTINUE`, `MIN`/`MAX`/`LIMIT`/`SEL`/`MUX`, `ATAN2`, user calls; strings only as below ([Strings](#strings)) |
| `logix/data-op` | an assignment Logix has a data instruction or a `CPT` for |
| `logix/conversion` | a conversion the controller would compute differently: REAL to an integer inside an expression or into a tag of another type (as the whole right-hand side into a tag of its own type it is written as a store), an integer `/` whose quotient meets a REAL, in ST or on a rung (`r := a / 2`, `a / 2 > x` with `x` REAL, `{ r := a / 2 }`, `GT(a / 2, x)`: the controller divides in REAL, 3.5 where nautilus gives 3; compute it into a DINT tag first), unsigned, bit-string, `LINT` and `LTIME` conversions, a `STRING` conversion other than `DTOS`/`STOD`/`STOR` as the whole right-hand side, a BOOL or `LREAL` conversion inside an expression, an integer *expression* converted to REAL |
| `logix/io-module` | an alias of a rack point whose module the hardware configuration has (`naut check --target logix`, `naut logix write` and deploy; see [I/O](#io-tag-aliases)) |
| `logix/alias-shared` | one tag on a rack output point: two aliases of it would both drive the output |
| `logix/hardware` | a hardware configuration whose `Local` module is the target's processor at its revision (`naut logix write` and deploy only) |

Every rule above is an error: the writer cannot write what it reports,
so nothing switches one off. The target also warns, where it writes the
program but not as nautilus runs it:

| Warning | What it says |
|---|---|
| `logix/pair-state` | `TAKEOVER_SCAN`, `HOT_TAKEOVER`, `PEER_READY`, `TAKEOVERS` and `TAKEOVER_HOLD` read a nautilus pair, and are constants (`FALSE`, `0`) on Logix, so logic gated on them never runs there |
| `logix/local-module` | the writer does not know the processor's own Local module, and writes the 1756-L85E's with only the catalog number changed (`naut logix write`, deploy, serve); or a CompactLogix 5370 L1's `target.logix.hardware` lacks its embedded `Discrete_IO` module (also `naut check`) |
| `logix/restart` | a memory member nautilus starts over on a restart keeps its value across a power cycle on Logix, as every Logix tag does (`naut check`) |
| `logix/downloads-no-agent` | `downloads: allowed` with no `target.logix.agent`: a download confirmed by flags goes to whichever logixd `--agent` or `NAUTILUS_LOGIXD_URL` names (`naut check`) |
| `logix/downloads-no-serial` | `downloads: allowed` with no `target.logix.serial`: any controller with the right name at that path takes the download (`naut check`) |
| `logix/tag-data-unkept` | a tag whose value the import kept as its upload had it ([values the program files cannot state](#values-the-program-files-cannot-state)) changed in the project or in its type's source, so a download that writes its value starts it at the project's (`naut check`) |
| `logix/tag-not-written` | a tag of the manifest that no program names, whose type or name Logix does not take, is left out of the write, so a download leaves it off the controller (`naut logix write`, deploy) |
| `logix/definitions-refused` | a write or download of the whole project would be refused, because a [definition no program uses](#definitions-no-program-uses) cannot go back as the controller had it (`naut check`) |
| `logix/alias-shared-input` | two tags alias one rack input point: Logix allows it, and the program reads one signal under two names (`naut check --target logix`, `naut logix write`, deploy) |
| `logix/st-source` | the text of an ST routine, read again as Logix reads it, did not hold the tokens the tree renders to (a character an L5X file cannot hold, such as a control character or invalid UTF-8, named with its line; or a member written with spaces round the dot, as in `s . Name`, that the program tag rename would change): the routine goes from the tree, without its comments and layout |
| `logix/string-unmeasured` | a string instruction's edge behaviour (text that is not a number, a result longer than the destination) is not measured on a controller ([Strings](#strings)) |
| `logix/reset-after` | a timer's `@logix reset: after` needs `Reset := t.Q` (its own done bit) and no rung but the `TON`'s own, after the call, reading the timer, nothing writing it after the call, and the `TON` called on one rung only: the controller resets it at the `RES` right after, so a rung anywhere else would see the done bit where the controller never shows it; move the read onto the `TON`'s rung after it, or delete the mark (the `RES` then goes ahead of the `TON`) |
| `logix/reset-unused` | a warning: a counter's `@logix reset: RES`, or a timer's `@logix reset: after`, where no rung binds its `R` or `Reset`, so the pragma has nothing to write |
| `logix/verbatim-rung` | a rung kept as Logix text (`@logix verbatim`, from an import that could not carry it) is written back unchanged, and nautilus does not run or simulate it |

Each is printed with its rule, and switched off like a structure warning.
In one POU, with an `@allow` pragma in its header, the reason after the
colon:

```iecst
PROGRAM Line_Logic
(* @allow logix/pair-state: the pair runs on the nautilus side only *)
```

For the whole project, in `nautilus.yaml` (the two that are about the
project, not one program, are switched off only here):

```yaml
check:
  disable: [logix/local-module, logix/restart, logix/downloads-no-serial]
```

That holds wherever the warning is printed: `naut check`, the editor,
`naut logix write`, deploy and serve. A pragma or a `check.disable` entry
that names an error rule, or no rule, switches nothing off, and `naut
check` says so. A deploy's own confirmation (that a download stops the
controller) is no warning, and nothing switches it off.

## Vendor idioms: `dialect: logix`

Some Logix idioms have no IEC block. `dialect: logix` in `nautilus.yaml`
adds blocks with Allen-Bradley semantics, written in nautilus, to every
program in the project. The nautilus runtime runs them, the writer emits
the native instruction, and the importer folds the native idiom back into
them:

```yaml
dialect: logix
```

| Block | Semantics | On the controller |
|---|---|---|
| `TONR` (`IN`, `PT`, `Reset` → `Q`, `ET`) | a TON whose `Reset` clears it while TRUE; `t:TONR(PT := T#1S, Reset := t.Q)` is a free-running pulse | in ladder, a `TON` with a `RES(t)` rung ahead of the timer's rung; in ST, an `FBD_TIMER` run by `TONR(t);`, its `.Reset` TRUE while `Reset` is TRUE or `IN` is FALSE |

The default dialect is `nautilus`, which adds nothing. An idiom with a
standard equivalent needs no dialect: the first-scan flag `S:FS` is
`FIRST_SCAN()` and the controller's calendar, `GSV(WallClockTime,,
LocalDateTime,…)`, is the `LOCAL_TIME` block, both standard in every
project. `LOCAL_TIME`'s millisecond is Logix's microsecond element divided
by 1000, so a ladder program reads it in an ST routine. The matching
SSV, `SSV(WallClockTime,,LocalDateTime,x[k])`, is the `SET_CLOCK` block
fed from `x[k..k+6]`; invalid dates are ignored as on Logix, and the set
does not survive a runtime restart or reach the host's clock. Any other
SSV class or attribute stays refused.

## Tag access and display: `logix:`

A Logix tag has two attributes the language does not model: who may read or
write it from outside (**External Access**) and how Studio shows its value
(**Radix**). A tag carries them under a `logix:` key, and only the Logix
writer reads it:

```yaml
tags:
  - { name: Mask,   role: state, type: DINT, logix: { radix: Hex } }
  - { name: Secret, role: state, type: BOOL, logix: { external-access: None } }
```

`external-access` is `Read/Write` (the default), `Read Only` or `None`; it
decides whether an HMI or another controller can touch the tag, so an import
keeps the upload's value. `radix` changes the display, never the value, and
the type decides which are legal:

| Tag type | `radix` |
| --- | --- |
| BOOL | `Decimal` |
| SINT, INT, DINT | `Decimal`, `Hex`, `Binary`, `Octal`, `ASCII` |
| LINT | the above, plus `Date/Time` and `Date/Time (ns)` |
| REAL | `Float`, `Exponential` |
| a structure, TIMER or COUNTER, STRING | none: a `radix` is refused |

The tag's data is written in that radix too (`16#0000_00ff` for a Hex DINT,
as Studio exports it), so the written file reads the same as the upload.
`ASCII` and `Date/Time` change only the attribute: their data stays decimal.
Leave the key out for Logix's own defaults (the import writes it only where
the upload differs). A value Logix has no such setting for is an error that
names the file holding it (`tags/logix.yaml`, say).

A third key, `constant: true`, marks a Logix **Constant** tag: the controller
will not let logic write it. `naut logix import --project` keeps Constant tags
and writes the key, and the Logix writer refuses a program that writes one (an
assignment, a coil, an output binding, a `FOR` variable), naming the line,
because Studio refuses it on verify. A tag passed to a `VAR_IN_OUT` is not
followed.

A fourth key, `data-exchange-id`, is an alias tag's **DataExchangeId**, the
GUID Logix Designer gives it (`{8-4-4-4-12}` hex digits in braces).
`naut logix import --project` writes the key where the upload has one, and
the writer gives it back on that alias tag, so the tag keeps its identity.
It's for an alias tag (one with `alias:`) only. Logix Designer drops the
GUID from any other tag when it imports the project, so on a base tag the
key is an error, and so is a value that isn't a GUID. `naut logix diff`
[compares the GUID by its value](/guides/logix-diff/#it-fails-closed).

A fifth key, `message`, carries a MESSAGE tag that no `MSG` sends (a CIP
Generic message, or any message with no `READ`/`WRITE` form): its
`<MessageParameters …/>` element, attribute for attribute and in order.
`naut logix import --project` writes it and you don't edit it. The writer
gives the message back as carried, only under `all-tags` like every tag no
program names, and refuses it by tag name when the text is not exactly what
the import writes. A program may not name it. `naut check` refuses the key on
a tag that has a type, an `init:` or an `alias:`. A message in a program's own
scope is not carried; the import notes it.

Where it reaches: tags at controller scope, including the controller tags a
program runs as a block instance (a timer a program declares keeps its
`external-access` on its `target.logix.controller-scoped` entry), their alias
tags, and the context tags of an FBD routine. A tag declared inside a program
takes the same three attributes as a `@logix` pragma on its `VAR` line (next
section). Program tags of an FBD program are written with Logix's defaults for
now.

## PID

Neither Logix instruction behaves like nautilus's `PID`, so the writer
writes nautilus's own as an Add-On Instruction, `NT_PID` (`PID` is a Logix
mnemonic), with the same pins. An import of the controller reads it back as
`PID`, as long as it is as the writer wrote it. An edited `NT_PID` is a block
of your own, and for now that import does not compile: the importer does not
yet translate the `S:FS` line in its body. A native `PID` or `PIDE` of the controller's is not turned into
it.

On the controller a `REAL` is 32 bits, not 64 as in nautilus, so a very small
error over a scan stops moving a large integral. A restart (`S:FS`) starts
the PID over, as in nautilus, and with `DT` unbound it measures the time
with a timer of its own. A PID whose call is skipped on that first scan (inside
an `IF`) keeps what it had. The block is checked against nautilus's in
nautilus's VM; it has not yet been built in Studio 5000 or run on
a controller.

`PID` is written from ST only: in an FBD or a ladder program it is not
translated yet, and a rung or a sheet that runs `NT_PID`, added in Logix
Designer, is not translated on import.

## Attributes on members, parameters and blocks: `@logix`

A UDT member, an Add-On Instruction parameter or local, and the block itself
take the same attributes as a tag (so does a program's own `VAR`, which is a
program-scope tag; its default `external-access` is `Read/Write`), plus a few of their own, in a
`(* @logix key: value, ... *)` comment on the declaration's line or the line
above it:

```
TYPE Limits : STRUCT
  (* @logix external-access: "Read Only", radix: Exponential *)
  Hi : REAL;
END_STRUCT
END_TYPE
```

| Key | On | Values | Default | What it is |
| --- | --- | --- | --- | --- |
| `external-access` | UDT member, block parameter, block local, program tag | `Read/Write`, `Read Only`, `None` | member `Read/Write`; Input `Read/Write`; Output `Read Only`; local `None`; InOut none stated | who may read or write it from outside |
| `radix` | the same | by type, as for the tag file's `logix:` key | the type's usual (`Decimal`, `Float`) | how Studio displays the value; its data is written in that radix too |
| `required` | block parameter | `true`, `false` | Input and InOut `true`, Output `false` | whether a call must wire it |
| `visible` | block parameter | `true`, `false` | `true` | whether the instruction shows the pin |
| `hidden` | UDT member | `true`, `false` | `false` | whether Studio hides the member |
| `bit` | UDT member (a `BOOL`) | a host and a bit, like `ZZZZZZZZZZPanel1.0` | none | the bit it is of a SINT that Studio adds to the type and hides. The import writes it for every BOOL of a type, and the writer puts the same hosts back. Once an edit has made another shape (a BOOL added without one, a bit used twice), they are all written as plain BOOLs, and Studio packs them itself |
| `constant` | program tag (a program's `VAR`) | `true`, `false` | `false` | a Logix Constant tag: logic may not write it |
| `pre-of` | block local, program tag (a `DINT`) | a timer or counter instance, `t` or `Ts[2]` | none | the variable stands for that block's `.PRE`: no tag is written, every use is spelled `t.PRE`, and its value is the PRE in the tag's data. The import writes it for a box that writes `t.PRE` |
| `reset` | block local, program tag (a `CTU`, or an array of them) | `RES` | none | the counter's `R :=` is written as `RES(c)`, as the controller's export had it, and not as the writer's own `CLR(c.ACC)OTU(c.DN)`. RES clears the count-up bit too, so on the controller an input still on at the reset counts once more, where nautilus does not count it. The import writes it for a counter it found reset with RES. It acts on a ladder's counters only: in an ST body a counter is written as `CTUD` with `.Reset`, mark or not. On a counter no rung resets it warns (`logix/reset-unused`); on any other type it is refused |
| `revision` | `FUNCTION_BLOCK` | `major.minor`, like `2.1` | `1.0` | the Add-On Instruction's revision |
| `vendor` | `FUNCTION_BLOCK` | text, `""` for an empty one | none: no Vendor attribute is written | its vendor |
| `class` | `FUNCTION_BLOCK` | `Standard`, `Safety`, `none` | `Standard` | its class; `none` is an export that states no Class attribute |
| `created-by`, `created-date`, `edited-by`, `edited-date`, `software-revision` | `FUNCTION_BLOCK` | text | the writer's own (`nautilus`, `2026-01-01T00:00:00.000Z`, the target's version) | the definition's header as an import carried it |
| `not-carried` | `FUNCTION_BLOCK` | the local tags and their types, like `"H : Sealed1"` | none | local tags of the controller's Add-On Instruction that the import could not declare, because their type is [source-protected](#definitions-no-program-uses). `naut logix write` of the whole project and a download that would send the block are refused: they would take the tags off the controller. Deleting the key says you want the block without those tags: a download then removes them on the controller, and `naut logix diff` shows them as CHANGED |
| `description` | `FUNCTION_BLOCK` | text, `$` escapes a quote (`$"`), a line break (`$N`) and `$$` | a generated line | the definition's Description; `""` writes none |

`naut logix import` writes the pragma wherever the upload is not at the
default, and `naut logix diff` reads a lost or changed one as CHANGED, a radix included. On any other target
and in the runtime it is a comment. A bad key or value, a blank line between
the pragma and its declaration, a pragma beside `a, b : INT;` or beside a line
with two declarations, two pragmas for one declaration, a mistyped key
(`Radix:`, `external_access:`), and a pragma on a declaration the Logix writer
does not read (a `VAR_EXTERNAL`: a controller tag, which takes the tag file's
`logix:` key) are errors on every
`naut check`, naming the line. A pragma binds to the declaration on its own
line, or, written alone, to the line directly below; code on both sides of it
is an error. The radix `ASCII` and `Date/Time` are refused on a block local or
parameter (nautilus does not write a value in them yet).

## I/O: tag aliases

A Logix program names a rack point through an alias tag. In nautilus that
binding is a tag's `alias:`:

```yaml
tags:
  - { name: StartPB, role: input, alias: "Local:1:I.Data.3" }
```

The program uses `StartPB`. The writer emits an alias tag
(`AliasFor="Local:1:I.Data.3"`). The nautilus runtime ignores the binding,
so the same source runs in simulation. It is the one place a hardware
address lives in the project.

The modules those points live on are the project's **hardware
configuration**: an L5X whose `<Modules>` section holds the controller's
chassis, its I/O modules, and any adapters and the modules under them.
`target.logix.hardware` names it:

```yaml
target:
  logix:
    controller: IOLine
    processor: 1756-L85E
    revision: "38.11"
    hardware: hardware.L5X
```

The writer copies that section into every project it writes, unchanged,
in place of the controller module it would otherwise generate. Nothing in
it is nautilus's: each module's identity, configuration and connections
are what Logix Designer exported. `naut logix import --project` writes
`hardware.L5X` from an export with I/O modules (below); a Logix Designer
export of the whole project works as it is, so changing the hardware is
changing it in Logix Designer and exporting over the file.

An alias of a rack point needs its module in the configuration, and
`naut logix write` and `naut logix deploy` check that before anything
reaches Logix Designer, and so does `naut check --target logix`, with the
same rule (`logix/io-module`): `Local:1:I.Data.3` needs a module in slot 1 of the
controller's chassis, `Remote1:1:I.Data.0` one in slot 1 under the
adapter `Remote1`, `Drive1:I.Speed` a module named `Drive1`. The error
names the alias, the module it needs and the modules the configuration
has; without a hardware configuration it says to add one. (Unchecked,
Logix Designer imports the project and then fails its build with
`RxTAG_ALIAS_TARGET_NOT_FOUND`, naming no tag.) The configuration's
`Local` module must be the target's `processor` at its `revision`
(`logix/hardware`). The check is whether the module is there, not
whether the point exists on it.

Verified on Logix Designer v38 and a 5580 on Logix Echo: a project
imported from an export with two 1756 modules in the controller's chassis
and a 1734 POINT I/O adapter with a module under it wrote back, imported
and built with no errors, downloaded, and ran in Run with its alias tags
driving the module points (Echo emulates no I/O, so nothing answers on
the modules' connections). Exported again from Logix Designer, the
`<Modules>` section was byte for byte the one imported.

## Bringing an existing program in

```bash
naut logix import --project ./line Line.L5X
```

writes a nautilus project from a full L5X export: the manifest (with
`target: logix` filled from the controller, and `dialect: logix` when the
export uses its idioms), the tags with their descriptions, UDTs as IEC
types (a type's and each member's description as the declaration's
trailing comment, `LineStatus : STRUCT (* … *)`), every ladder routine as a PROGRAM, and every Add-On Instruction as a
FUNCTION_BLOCK in `lib/`. A Logix program with several routines becomes
one PROGRAM per routine (`<Program>_<Routine>`), and the manifest's
`target.logix.programs` records which files are that one program, its main
routine, and the order its routines run in (the `tasks:` order). Its own
tags go in the tag file as `<Program>_<Tag>`, marked
`logix: { program: <Program> }`, with their values, descriptions and
attributes, including a tag no routine names
([`naut logix diff`](/guides/logix-diff/#a-program-with-several-routines)
compares them as that program's). Alias tags, and rack points the logic names
directly, become tags with `alias:`. A rung that names an alias tag comes
in like any other: the tag takes its target's type, whether the target is
a tag, a member of a UDT or Add-On Instruction instance, an array element,
a bit (`Status.5`) or a rack point's bit (`Local:1:I.Data.3`). An alias the
import cannot type, such as one of a whole rack word, is refused by name.
Every other input starts at the export's value, or at its type's zero
when the export has none, so `naut run` runs the imported project with
no driver. An alias gets no start value: it is the I/O point, and a start
would hide a missing I/O driver. A rung that reads one faults until a
driver delivers it, and the import's notes list those tags.
An export with I/O modules also gives the project its hardware
configuration: `hardware.L5X`, holding the export's `<Modules>` section
unchanged, and `hardware: hardware.L5X` in the manifest, so the write-back
carries the same modules and the alias tags land on them. (An export whose
only module is the controller's own gets none: the writer generates that
module from the processor.) Data types and Add-On Instructions that no
program uses are kept too, in `definitions.L5X`
([below](#definitions-no-program-uses)). The `<Controller>` attributes the writer can't
know come in as `target.logix.controller-attributes`:
`AutoDiagsEnabled` and `WebServerEnabled` (`"true"` or `"false"`),
`InhibitAutomaticFirmwareUpdate` (`"0"` or `"1"`) and the controller's
`DataExchangeId` (a GUID in braces), each written only where the export
differs from what the writer gives that processor family. An absent key is
the family's default. Logix Designer gives every project a
`DataExchangeId`, so an import always carries one. Any other key, or a
value Logix has no such setting for, is an error naming the manifest. So is
`AutoDiagsEnabled` or `WebServerEnabled` for a processor whose controller
has neither (a CompactLogix 5370, such as a 1769-L16ER-BB1B).
A CompactLogix 5370's `<EthernetNetwork>`,
its Device Level Ring supervisor settings, goes into `hardware.L5X` too,
as the export has it, when it isn't Logix Designer's default, even for an
export without I/O modules. The write gives it back in place of the
default, so a download never resets a ring supervisor, which could take
its ring down. A configuration without one gets the
family's default, which for a 5380 or 5580 is none.
A preset the logic writes, such as
`MUL(DelaySec,1000,t.PRE)` ahead of the timer (common in Add-On
Instructions), comes in as a DINT of its own, `t_PRE`, seeded with the
export's `PRE`. The logic writes it, a read of `t.PRE` reads it, and the
call runs on it (`t:TON(PT := TO_TIME(t_PRE))`), so the timer times what
the logic computed rather than the export's value. An element at a literal
index (`Ts[3].PRE`) gets `Ts_3_PRE`; one at a computed index is refused by
name. A rung with no nautilus form is never guessed at:

- When every tag it names is a declared nautilus variable, the import keeps
  it as its Logix text, a rung that holds only a pragma:
  `RUNG r4 (* @logix verbatim text: '<rung>', operands: '<tags>', reason: '<why>' *)`.
  The Logix writer sends that text back byte for byte, so
  `naut logix diff` finds the rung the same as the upload's.
- Nautilus does not run or simulate a kept rung. `naut run`, `naut build`,
  `naut test` and `naut deploy` refuse a project that holds one, naming the
  rung.
- On a Logix target, `naut check` and the editor warn about it
  (`logix/verbatim-rung`; an `@allow` with a reason silences the warning) and
  analyse the rest of the file around it, taking the rung as a read and a
  write of each of its operands. On any other target it is an error.
- An Add-On Instruction call's enable rung goes with the call: both are kept,
  or both are comments.
- A rung that names a rack point directly, a tag the import could not
  declare, or a timer, counter or MSG instance stays a comment, with the
  reason it was not kept.
- The import's summary counts the kept rungs by reason.

The import checks its own ladder: it writes each imported ladder routine and
Add-On Instruction back through the Logix writer and compares every rung with
the export's. A rung that does not come back as the controller has it is kept
as its Logix text (reason `self-check`), or as a comment where Logix text can't
hold it (a rung that names a timer, counter or block instance), and then the
routine is not complete. A routine the writer refuses comes in as not complete
too. Structured text and function block diagram routines are not checked this
way.

`--comm-path` and `--host` fill in how to reach the controller.

A ladder `TND` comes in as the `( RETURN )` coil and goes back out as `TND`:
both end only the routine they are in (a main routine, a called routine or an
Add-On Instruction's logic). It must be the last element of its rung.

### Names that are IEC keywords

Logix takes a tag, program, data type, member or Add-On Instruction called
`Retain`, `Type` or `Constant`. Those words are the language's own in
IEC 61131-3, so the import puts one `_` after such a name (`Retain_`), and
every write, online edit and diff takes it off again: the controller keeps
its own name. A tag `retain` of program `Line` is `Line_retain_` in the tag
file. A name you write that way yourself goes to the controller the same
way.

Logix refuses 25 words as the name of a tag, a data type, an Add-On
Instruction, one of its parameters or a local tag: `IF`, `THEN`, `ELSIF`, `ELSE`,
`END_IF`, `FOR`, `TO`, `BY`, `DO`, `END_FOR`, `WHILE`, `END_WHILE`, `REPEAT`,
`UNTIL`, `END_REPEAT`, `CASE`, `OF`, `END_CASE`, `RETURN`, `EXIT`, `AND`, `OR`,
`NOT`, `XOR` and `MOD`. A write refuses them (`logix/name`), by name and source
line, before anything is sent: rename it. This holds for a Logix program's own
tag too (`Line_if_` for program `Line`'s `If`), whoever names it. A data type
or Add-On Instruction cannot be called like one of Logix's own types either
(`Timer` or `Counter` with members other than the import's stand-in, `Int`,
`Real`, `Bool`, `String`, `Dint`, `Lreal`); an Add-On Instruction cannot be
called `Time`, `Sint`, `Lint` or `Uint` (a type of that name is read as the
builtin), nor like an instruction the writer emits (`Xic`, `Ons`, `Move` …).

A data type's member takes every word, these 25 included: a member `Mod_` or
`And_` in the project is the controller's `Mod` or `And`, and an upload that has
one imports and writes back as it was. `TRUE` and `FALSE` stay refused as a
name of any kind, a member's too: Logix takes the name, nautilus does not,
because `TRUE` is a literal here. Every other word of the language is a name on
the controller, as it is here.

A Logix tag called `True` or `False` (any case) is a name Logix takes, and in
its structured text and FBD the name is the tag: with a tag `True` at 0,
`y := True;` stores 0. In nautilus it is the literal. So `naut logix import`
does not carry an ST routine, an FBD sheet, or an Add-On Instruction's ST or
FBD body that names such a tag by a bare name, an element or a bit of it
(`True[0]`, `True.3`) or as a program's (`\Prog.True`); a member `x.True`, a
string and a comment name nothing. It is incomplete, and the note names the
tag: rename it in Logix and export again. A rung's `CPT` or `CMP` text that
names a BOOL tag so called stays as its Logix text. A ladder rung that names
the tag as an operand is kept as its Logix text and goes back as it was; a tag
the import declares anyway (a block's local or parameter, a tag no rung names)
comes in as `True_`, and `naut logix write` refuses that name until it is
renamed.

`naut logix write` refuses, by line, what Logix would read as that tag: a
compare against a BOOL literal (`EQ(b, TRUE)`: use a contact on `b`, negated
for `FALSE`; `NE` the other way) and a contact or a coil on the literal itself
(leave out a contact that is always true). A BOOL literal anywhere else (a
`MOVE`, an ST assignment, a block's argument) is sent as 1 or 0.

### The instruction a box was

`{ d := a + b }` is what both `ADD(a,b,d)` and `CPT(d,a + b)` compute. Where
the controller's instruction is not the one the writer picks for that shape,
the import names it on the assignment, and it goes back as it was:

```
{ d := a + b (* @logix CPT *) }    { n := 0 (* @logix CLR *) }
{ d := -a (* @logix NEG *) }       { n := a MOD 3 (* @logix MOD *) }
```

The name says which box, and nothing about the value. Change the value to one
that box can't state, and the writer picks the instruction from the shape
again; delete the comment for the same. An `SQR` and an `XPY` have no such name
and go back as a `CPT`: Logix Designer 36 renamed both (`SQRT`, `EXPT`).

An ST routine comes in as written, but for what Logix spells otherwise
(each a fixed mapping, on the line the export has it): a string
instruction's procedure form becomes its IEC function's value
(`CONCAT(a, b, d);` is `d := CONCAT(a, b);`, `DTOS`, `STOD` and `STOR` the
conversions in [Strings](#strings)), `SIZE` of a declared fixed array its
length, a literal, which the write-back keeps as that literal, `s.LEN`
`LEN(s)`, a REAL stored into an integer `REAL_TO_DINT` (the store rounds
halves to even, as the conversion does), and the literal `1` or `0`
stored into a BOOL `TRUE` or `FALSE`. A string type of the project's own
length is a `STRING` alias with its length (`naut` does not bound a
string to it). `MID`, `INSERT`, `DELETE`, `FIND`, `RTOS`, `UPPER` and
`LOWER`, an instruction that is not a statement of its own, a literal
operand, a `CONCAT` into its second operand (into its first, the
append form, comes in as `d := CONCAT(d, b)`), `SIZE` of an array
parameter (its size is the caller's), a `.LEN` write and a `.DATA`
access are refused by name, and the
routine is reported incomplete; so is a rung that reads a string's `LEN`
or `DATA`. A string tag's value comes in as its initial value and is
written back. An Add-On Instruction local's value is noted, and `naut
logix write` refuses it by name, since the writer writes that one empty
(#1842).

An Add-On Instruction called from an ST routine comes in as an instance call
and goes back as the Logix instruction: `Pump(p1, Go, 5, n);` is
`p1(Start := Go, Speed := 5, Total => n);`. A Logix ST call binds only the
Required parameters (measured on a v38 controller; one operand more or fewer
fails the build): the Required Inputs, every InOut and the Required Outputs,
in the definition's order. A parameter that is not Required keeps the
instance's own value, and a call cannot bind it, so the writer refuses a
nautilus call that names one. An operand is a tag, a member or element of
one, or a plain decimal number (`1` or `0` for a BOOL parameter, spelled
`TRUE` and `FALSE`). A Required input a call leaves out is written back as the
instance's own parameter, which keeps its value, as IEC does. A call with
another number of operands, an expression, a hexadecimal, signed-plus or
underscored number, `TRUE` or `FALSE` as an operand, or an instance that is not
a tag of that type is refused by line, and the routine is reported incomplete.

A ladder call comes in the same way: `Pump(p1,5,n)` is
`p1:Pump(Speed := 5, Total => n)`. An input the call has no operand for is
left out and the instance carries its stored value; a BOOL one the rung's
power would land on is bound to itself (`NB := p1.NB`), which writes back as
no operand. A call of a block with an FBD body stays as its Logix text, named
in the report, when it is behind a condition (or behind a call with a BOOL
output): the controller skips such a call, and nautilus could not.

An FBD routine comes in as an FBD program (`.fbd`). Each sheet is a
`NETWORK` titled with the sheet's description. Each block is spelled the
IEC way: BAND, BOR, BXOR and BNOT as AND, OR, XOR and NOT, SETD as SR, RESD
as RS, OSRI as R_TRIG, and TONR as TON, or as the dialect's TONR when its
Reset is wired. A block with no state of its own is a wire named for its
backing tag (`GT_01 = GT(Level, LevelHi)`); one with state, like an Add-On
Instruction call, is an instance named for its backing tag. An OCon/ICon
pair is a wire read in a later network. A pin no wire feeds keeps the
backing tag's stored value. A function takes it as a literal. An instance
starts at it: a stored setting (an Add-On Instruction's configuration, a
TONR's PRE, a latch that is set) becomes the declaration's structured
initializer, `StartDelay : TON := (PT := T#5S);`, and the call leaves the
pin out, so the instance keeps it as Logix does.
An Add-On Instruction's output starts at its stored value only where
that value is state: an output its logic writes on every run before
reading it (a clock's date, an `OTE`), in a routine that runs every scan
with no feedback wire reading it, is a snapshot of the day the project
was saved, and is left out. A latch, a write under a condition, or an
output the import cannot judge keeps its stored value.
Elements that data flow leaves free run left to right, as Logix runs them.
The routine keeps Studio's drawing: a `(* @layout relative` block puts
every element at its sheet's coordinates, so the FBD editor shows each
sheet as Studio users know it, and the writer gives the positions back.
The editor draws one box per tag in a network, so where Studio reads a
tag through two IRefs in one network, the first one's position is the
chip's and the other read is drawn from it. A read of a tag that the same
network also writes is drawn on the coil's own wire, with no box at all.
The file keeps each of those boxes in a `(* @own-boxes … *)` comment, by
where it is read and at Studio's position, and the writer draws it again,
so the routine still writes back as Studio had it (see the
[FBD language page](/languages/function-block/)).
What the import cannot keep that way it reports (`layout-merged`), and
the file carries a `(* @logix-merged … *)` line saying so: two ORefs of
one tag in a network, an IRef Studio left unwired, or a read whose place
the import cannot find. `naut check --target logix` and the writer refuse
such a routine by name and say which box would be lost. The logic is not
in question. To write it with nautilus's drawing anyway, delete the
`@logix-merged` line, an explicit edit you can see in review. A tag
written through two ORefs is the exception: the program writes it in two
statements, which a Logix FBD routine cannot hold, so that routine is
refused either way. A write is also refused when an `@own-boxes` line
names a place nothing reads any more, or is not one `r:<place> x,y`
entry, or names a place twice.
When one Studio IRef is both a chip and a kept box (it also feeds a read
drawn on a coil's wire), dragging the chip moves the chip only: the
written routine then has two IRefs, the chip's where you dragged it and
the kept box at Studio's place. That is your edit, not one the writer
makes.
A main routine that only calls each of the program's other routines once
(JSRs and nothing else) is not a file: its calls, left to right, become
the order of the program's tasks. A sheet with something that
has no nautilus form is kept as a comment and reported. Logix reads an FBD
routine's input references once, when the routine starts. So where a
routine reads a tag it wrote on an earlier sheet, a nautilus run sees this
scan's value and Logix sees last scan's; the import counts those reads per
routine. Two more differences only a nautilus run of an imported routine
sees: OSRI does not fire on the first scan in Logix (R_TRIG does when its
input is already set), and a REAL result stored in a DINT wraps in Logix
where nautilus faults.

The writer turns an FBD program back into a Logix FBD routine, block for
block: each network a sheet, each function a block on its wire's backing
tag (a new one gets a name like `BAND_01`), each instance a block or an
Add-On Instruction on its tag, a wire read in a later network an OCon/ICon
pair, a NOT on a line a BNOT, and positions from the layout block (an
element with none is placed by its column). A conversion goes away where
Logix converts at the pin itself: a number into a compare or math input,
a REAL into an integer tag, a timer preset. An instance's initializer
and a function's stored value go into the backing tag's data, never onto
the pin as a literal, which would override a tuned value every scan. The
literals Studio drew as literal input references are listed in a
`(* @literal-refs *)` comment after `END_FBD`, writer metadata the
compiler and the runtime skip, as the editor's `@layout` is: a listed
literal is written as that IRef, any other is the stored value. Moving a
chip or laying the diagram out again never changes which is which;
renaming or deleting the block it feeds carries the list along. A routine
imported before the list existed keeps the IRefs it was drawn with: its
first edit writes the list from them. On
a running controller, a routine edit never writes a block's data: a
setting the source changed is refused, naming the controller's value and
the project's, and so is a block the edit adds, whose backing tag would
be a new tag (see `--online` [below](#the-loop)). `naut check --target logix` runs the same rules,
and refuses by name what Logix FBD computes another way or has no form
for: a block it has none of (LIMIT, ABS, TOF), an integer into a compare
or math block (Logix computes those in REAL: write `DINT_TO_REAL(x)`, and
`7.0` rather than `7` where every operand is a number), a TIME or BOOL
into one, two conversions in a row or a conversion read through a
connector, an output binding (`Q => x`), EN or ENO, an instance called
twice, a tag two statements write. An Add-On Instruction instance's
initializer is its tag's data, as in ladder and ST (see the table above);
a running controller's existing tag keeps its values.

To check what came in, write it back and compare the logic with the
export:

```bash
naut logix write -o back.L5X line/MainProgram.ld
naut logix normalize --logic --check back.L5X Line.L5X
```

The write takes the controller, processor, revision, program, routine and
task (`continuous: true` for a continuous one) from the imported
`target: logix`, and each tag's initial value and description from the
tag file; the file claims the Logix Designer release of that revision, as
an export does (`SoftwareRevision="36.00"` for a v36 controller), and each
UDT carries its descriptions back. `--logic` compares programs, routines, rung text and comments,
and each tag's name, scope and type, and lists every difference; the two
files' envelopes always differ (the writer emits a whole project). The
import keeps two things a nautilus project would otherwise change. A
controller-scoped timer, counter or Add-On Instruction instance is a block
instance in nautilus, so it is declared in its program; the manifest lists
it under `target.logix.controller-scoped`, with its description, and the
write puts it back at controller scope, where a client reading
`AcceptTmr.ACC` finds it. And the manifest sets `all-tags: true`, so a
controller tag no imported routine names, such as one only an
EtherNet/IP client writes, is written back too; the tag file types each
tag (`type: DINT`, where `init: 0` alone would be a REAL). A tag with no
nautilus type (a `MESSAGE`, a multi-dimensional array), or with one the
target does not carry (a `LINT`), stays in the tag file and is reported,
because the write cannot create it; a string with a value, or a
structure whose string member has one, is reported as a tag the write
refuses by name.
On the public yardstick, `examples/batch-skid/line/Line.L5X`, the
comparison finds no differences.

On a private corpus of 52 real production exports (a measurement we cannot
publish the inputs of), 98.3% of rungs import, 83% of ladder routines import
whole, and most complete routines write back
identically or equivalently. `COP` and `CPS` import when they copy like
for like (a whole array or structure, or a slice at constant indexes) and
write back as the instruction they were. An `MSG` of type CIP Data Table
Read or Write imports as a [`READ` or `WRITE`
block](https://github.com/joyautomation/nautilus/blob/main/docs/functions.md#read-and-write-another-device)
on a `channels:` entry for its peer, and writes back as the `MSG` it was.
A socket message (CIP Generic) that an `MSG` sends, and the byte-buffer
copies that build its payload, stay refused. One no `MSG` sends is carried
(see `message`, above).

### Definitions no program uses

A controller often holds data types and Add-On Instructions that none of its
programs use. nautilus writes a definition only when something uses it, so a
download of the project would take the others off the controller. The import
keeps them, exactly as the controller has them, in a file of their own:
`definitions.L5X`. It prints how many:

```text
3 types and 2 Add-On Instructions no program here uses are kept as the controller has them in definitions.L5X; a write or download of the whole project sends them back unchanged
```

`definitions.L5X` is the controller's copy. It is not for editing: the
manifest records its hash under `target.logix.definitions`, and a file that
was changed, cut short or lost is an error in `naut check`, and stops a write
of the whole project. Commit it with the project. To change a definition,
change it in Logix Designer and import again.

```yaml
target:
  logix:
    definitions:
      file: definitions.L5X
      sha256: 4270…8604
      sources:                # the hash of each one's source in lib/
        BatchPlan: "f12d…b6e0"
        BatchTotal: "ce7d…1470"
```

Each definition also has its source in `lib/`, so a program can start to use
it. What `naut logix write` of the whole project and `naut logix deploy
--download` send:

| The definition | What is sent |
|---|---|
| No program uses it, and its source is as imported | The controller's copy, unchanged. |
| A program uses it now | The source in `lib/`, if it comes out as the controller has it or you edited it. If nobody edited it and it still comes out different, the write or download is refused. |
| No program uses it, and its source was edited or deleted | Nothing: the write or download is refused. |
| It is built on a definition that now has other members, parameters or local tags, or other defaults for them | Nothing: the write or download is refused, since the data stored in the controller's copy may no longer fit. |

A refusal names the definition and the reason (`logix/definitions`). Taking
the definition's line out of `sources:` settles it: the controller's copy is
then no longer sent, so one that no program uses is left off the controller.
`naut check --target logix` shows the same refusals as warnings
(`logix/definitions-refused`, which `check: disable:` can silence), because
`naut logix write --onto`, an online edit and the download of an FBD program
leave the controller's own definitions in place and are not held up by them.
A missing or edited `definitions.L5X` is an error
in `naut check`, so it stops every command that checks the project first.

A source-protected Add-On Instruction is kept the same way. Whether Logix
Designer takes it back from such a file has not been measured. A block with a
local tag of such a type is [marked `not-carried`](#attributes-on-members-parameters-and-blocks-logix),
and is not sent without it: a project that records its Logix programs still
sends its routines (online, `--onto`, a download) and leaves the controller's
block as it is. A project of one ladder or ST routine can't: make the change in
Logix Designer. The import's notes name such a tag; `naut check` doesn't.

A download is refused before anything is sent, with the same words as the
write. After it, the check of what the controller holds also looks for each
kept definition by name. A download from the editor is refused as well when the
program text it sends no longer uses a definition that the saved program uses:
save the program first.

Writing one program of several, or a file the project's task does not name, is refused and says
what to do instead, so the definitions are never left out silently.

In the L5X the definitions written from source come first, then the kept ones
in the order the export had them. A project imported before nautilus kept
these definitions works as it did: it has no `definitions:`, and importing a
fresh export adds it.

A kept Add-On Instruction that a program starts to use goes from its source
in `lib/`. One exception: when you have not edited that source and it differs
from the controller's copy only in a default value the controller keeps in
its packed L5K form (a local tag's default, which the source has no way to
state), the controller's copy goes instead, and the write says so by name.

### Values the program files cannot state

Some tag values have no place in the project's files: the local tags of an
Add-On Instruction instance, which the controller exports only in its packed
L5K form, or the outputs of a block an FBD routine calls, which the block
rewrites every scan. The import keeps the data of each such tag as the export
has it, in `definitions.L5X`, and says how many:

```text
2 tags hold values the program files cannot state; definitions.L5X keeps their data as the export has it, and a download that starts such a tag at the project's value starts it there instead
```

The manifest lists them under `tags:`, each with a hash of what the project
said about the tag and its type's source at the import:

```yaml
    definitions:
      file: definitions.L5X
      sha256: cf86…352a
      tags:
        Spare: "6e68…ce44"
        "Line.s1": "be31…a99"
```

A download keeps the controller's own value for a tag it already has as it
is; nothing changes there. The kept data goes only where a download would
start the tag at the project's value: a controller with no project,
`--reset-values`, a tag the controller lacks, or one whose type or shape
changed. The plan names each such tag, with the date of the upload:

```text
    Spare starts at the value of the import's upload (Tue Dec 01 08:30:00 2026)
```

An online edit and `naut logix write --onto` never send it. Nor does a
download of one FBD routine, which has no place for it: its plan says, on the
new tag's line, that the tag starts at the project's value.

Some tags are not kept, and the diff stays REFUSED for them, as it would
without the import keeping anything:

- A tag whose data holds a timer's or a counter's preset that is not your
  project's. A preset you write in the source is code, so the kept data may
  go only when it holds that very preset: nautilus reads each preset in the
  packed data (an Add-On Instruction's local timers, an FBD timer) and
  compares it with your source's, at the import and again at every write.
  A preset your logic sets (`t_PRE := DelaySec * 1000`, which the import
  writes for a block's preset that the logic computes) has no literal, so
  it goes with the data, and the plan says so:

  ```text
      Line.s1 starts at the value of the import's upload (Tue Dec 01 08:30:00 2026), the presets of Dly included: its logic sets them, and no literal states them
  ```

  A layout nautilus cannot read with certainty (a CONTROL, more than 32
  BOOLs, a timer inside an array or a structure) keeps the tag REFUSED, and
  so does an FBD timer whose PT a tag drives. The import names each one and
  says why.
- An Add-On Instruction instance whose data your project's block would read
  into other members. The import declares a block's locals in the order its
  rungs first use them, so they can be in another order than the
  controller's. The data is kept only when every member reads the same
  value either way.
- Every tag of a project whose only Logix program is one FBD routine. Its
  download keeps the controller's values and refuses an empty controller, so
  no command of that project would send the kept data.
- An FBD routine's own program-scope block instance.

When your project states another value for a kept tag that the diff can read
(an output an FBD routine's block rewrites each scan, say), the diff still
reads the tag SAME, as a download would send it, and adds a line with the
project's own value:

```text
SAME            tag Beat
    kept as the import's upload had it (definitions.L5X); the project's own value is another: initial value differs: upload map[...Q:true], project map[...Q:false]
```

A literal on an FBD block's pin (`Beat(Go := TRUE)`) is logic: the routine
writes it into the block before the block runs, every scan. Editing it
changes the routine, which the diff names. A value the source states in the
instance's declaration (`Beat : Pulse := (Go := TRUE)`) is the tag's data,
and editing it ends the kept data, by name.

Once you edit the tag or its type's source, the kept data no longer fits the
project, so the project's value goes. The plan, `naut logix write`,
`naut logix diff` and `naut check` name the tag (the warning `logix/tag-data-unkept`, which `check:
disable:` can silence). Taking the tag's line out of `tags:` starts it at the
project's value without a word.

## Writing a project back onto the controller's export

```bash
naut logix upload -o now.L5X ./line
naut logix write --project ./line --onto now.L5X -o line-new.L5X
```

is for a project whose Logix program has several routines
(`target.logix.programs`). It compares the project with the upload, routine by
routine, and puts only what the project changed onto it. Everything else in
the file stays as the controller has it: when the project changes nothing, the
result is the upload, byte for byte. Use a fresh upload of the whole
controller.

It writes three things:

- **routines**, changed or new. The generated main routine is one of them, so
  moving an entry in `tasks:` is written too;
- **new tags**, with their values. A new program tag with the name of a
  controller tag is refused while an alias or another routine of that program
  means the controller's, because Logix looks in the program first: give it
  another name;
- **block settings** the source states: a timer's or counter's preset, or an FBD
  block's stored value.

Anything else that changed since the import refuses the whole write and is
named: a data type, an Add-On Instruction, a module, the task, a tag with another
type or other attributes, a routine in another language. Change those in Studio
5000 and import again. What the import does not carry, such as a tag that is
open to OPC UA, differs from the start: while neither side changes it, it stays
as the controller has it, and every plan lists it. Nothing is ever removed: what only the controller has is kept and
listed. Tag values are not compared, because those of a running controller are
the plant's; the result keeps the upload's, and a changed `init:` is not written.

Some differences are left alone and listed under **NOT sent**:

- a tag's description, or the text of an Add-On Instruction, when nothing else
  about it differs: change it in Studio 5000;
- a routine that cannot be compared, such as an FBD routine with connectors. A
  change you made to it in the project is not sent either;
- a routine the import did not carry whole (its header says NOT deployable), or
  one that calls a block it did not carry whole. It is never sent, also not when
  you name it;
- whatever the controller changed, or deleted, since the import (below).

A replaced routine is the project's, and the project does not carry everything
the controller's says beside the code. It keeps the controller's description of
the routine, and for FBD the sheet size and the shown pins. These go, and the
write names each one first:

- a comment the controller's ST routine has and your file lacks (the comments in your own file go along);
- an FBD routine's text boxes and sheet descriptions;
- a rung comment your file does not have;
- the place of a block that was moved in Studio 5000. Moving a block is not seen as
  a change of the routine.

`-o` never writes over the upload, or over a file that is not an L5X export.
When a write is refused, a result from an earlier run stays where it is, and the
message says so.

### Structured text goes as you wrote it

An ST routine goes out as your own text wherever that says what the writer
would say: your comments (`//`, `(* *)`, `/* */`), your blank lines and
indentation, and your parentheses, or none. A routine every statement of which
the writer would not respell goes back as the import found it, so an untouched
Studio routine compares as `SAME`. What the writer still spells its own way:

- `TRUE` and `FALSE` as `1` and `0`;
- a timer or counter call, and a conversion;
- a literal written in another base or with underscores (`16#FF`, `1_000`), a
  `T#` or typed literal, and a name written in another case than its
  declaration;
- the labels of a `CASE` arm (single values before ranges);
- a statement that mixes operators in a way Logix may order differently than
  nautilus (an operand of `MOD`, a `NOT` or a unary `-` next to another
  operator, one comparison next to another). The operator order is the table
  of operators in the *Logix 5000 Controllers Structured Text Programming*
  manual (1756-PM007), read from a copy of it and not measured on a
  controller.

Such a statement is written from the tree, fully parenthesised, and its
comments go on the lines before it (a comment after it on its line stays
there). White space at the end of a line goes as written. Blank lines at the
start and the end of the routine do not: the file cannot tell them from the
gap after the declarations, so a routine compares as the same without them.

Before a routine goes into the file, the text is read once more, by a reader
that follows Logix's rules, not nautilus's: block comments do not nest, `//`
runs to the end of the line, `&` is AND, and a character Logix has no token
for (nautilus skips it), a byte an XML file cannot hold, or a `REGION` line
fails. Its tokens must be the tokens of the tree's own text, apart from parentheses. A
statement that fails goes from the tree with its comments before it; a routine
that still fails goes from the tree without comments, and the warning
`logix/st-source` names it. Switch that warning off with `@allow` (with a
reason), or fix the text.

- After a download or an online edit the controller's routine is read back,
  and a difference in comments or layout alone does not fail the check (the
  same verdict `naut logix diff` gives, EQUIVALENT-TEXT): the log names the
  routine. A difference in the code does fail it. Measured on one character:
  Logix gave an emoji back as the text `&#x01F600;`; the code is not affected,
  and naut does not change the character or decode it.

- A comment that starts `@allow` or `@logix` is ours and is not sent. If it
  also holds your own words, those do not go either: put them in a comment of
  their own.
- A `(* … *)` comment with another `(* … *)` inside is one comment as sent,
  with the inner delimiters broken up (`(* a ( * b * ) c *)`), as Logix does
  not nest them. That Logix reads it so has not been measured in Studio 5000.
- Non-ASCII text in a comment goes as it is in the file, and a `;` on its own
  is dropped (it is no statement). Neither has been measured in Studio 5000.
- An Add-On Instruction's ST body is not written this way yet.

### Who changed it: `logix-base.json`

The import writes `logix-base.json` beside `nautilus.yaml`. It holds a
fingerprint of each routine as the controller had it and as the project has it,
and the controller's value of each block setting. It also lists the names of the
controller's routines and tags, and a fingerprint of whatever else differed
right after the import. Commit it. With it, a routine that differs is not
a riddle:

| Since the import | `write --onto` |
|---|---|
| the project changed it | writes it |
| the controller changed it | leaves the controller's, and says so: import it again |
| both changed it | refuses, and names it |
| both hold the same now | has nothing to do |
| neither changed it, yet they differ | leaves the controller's, and says so |
| it was deleted on the controller | does not add it again, and says so; refuses if you changed it too |

"Import it again" writes every source file of the project again. Edits you made
to other routines are lost, unless they are in version control or on the
controller by then.

A `logix-base.json` written by a naut from before ST routines went out as you
wrote them holds project fingerprints of the old text, in which every
operation had parentheses and comments were gone. Read as it stands it would
call each ST routine changed in the project. It is read as no base instead, and
the message says why: import again, or record each routine with
`naut logix base --accept PROGRAM/ROUTINE --from <a fresh upload>`, which keeps
the file's other entries, its settings and its lists, and drops only the old
entries of ST routines. (Deleting the file by hand loses those too.) The
accept takes the project's present text of that routine as unchanged: a routine
nobody edited is then left alone, and an edit made in Studio stays. A project
edit made before the upgrade is not seen; send it with `--overwrite`. Each ST routine waits for its own accept (the file lists them under `awaitingAccept` until then).
One
accept also brings back the entries of the ladder routines, which are refused
until then. A project with no ST file keeps its base as it is. Until then a
routine that differs is refused, never sent.

A comment or a description counts as a change, so a routine that got one in
Studio after the import is not overwritten unseen. A block setting follows the
same table: a preset tuned on the controller stays, while the source still says
what it said at the import.

A tag that was deleted on the controller is not added again either. If a routine
that would be written uses it, the write refuses. To add it again, accept that it
is gone: `naut logix base --accept Line.Spare --from now.L5X`.

A write with `-o` adds to `logix-base.json` what it sent. Once you have loaded
the result, the next write sees that the controller holds your own last change,
and not somebody else's. A write to standard output records nothing, so load what
`-o` wrote.

Writing or editing online again, onto an upload that holds your last write, proves
that it was loaded. `logix-base.json` then takes it as what the two have in
common, in place of what the import found. From there on, a preset tuned on the
controller stays, and so does a routine put back to its old version there.

Until a write has seen that, it cannot tell whether its last result was loaded:

- if somebody put the routine or preset back to what it was at the import, the
  next write sends yours again. The plan says so before it does: *the last write
  held it too: if that was loaded, it was changed on the controller since*;
- if somebody changed it to something else, it counts as changed on both sides.
  To avoid that, upload once after the load and run the write again. It has
  nothing to send, and it notes that the controller holds your write.

After **both changed it**, look at the difference with `naut logix diff`, bring
the controller's change into your file by hand, and accept the controller's
version as the new base, one routine at a time:

```bash
naut logix base --accept Line/Calc --from now.L5X --project ./line
```

It prints what the next write replaces. If the routine changes on the controller
after that upload, the next write refuses again. A block setting is accepted by
its name, such as `Line.T1.PRE`.

The base also names the controller it was made from. An upload of a controller
with another name is refused, because the base's record of what that controller
held says nothing about this one. If it is the same controller under a new name,
restamp the base with `naut logix base --controller NewName --from now.L5X`; that
changes only the name, and everything else in the file is still believed, so use
it for a rename and nothing else. For another controller, run `naut logix import`
from its export, which writes the project's source files again.

A one-routine project's file holds only its timer and counter presets, and
names its controller the same way (every verified download or online edit
writes it). An online edit of another controller does not believe those
presets: it judges as with no record, refusing a preset the project and the
controller differ on, and says so; a verified download or online edit then
records them for that controller. A file that names no controller (an older
one) is believed as before, and an online edit does not name it while a kept
tune is in it: it is named when every entry was read from this controller (a
download, or an edit that keeps no tune), or by the command below. For a
renamed one, `naut logix base --controller NewName --from now.L5X` works on
this file too (the plain restamp: it changes the name and no entry, and says
how many presets the file now vouches for).

A project without the file, or with one that does not read (a merge conflict left
in it, a format this version does not know), counts as having no base. A routine
that differs, or that the controller does not have, is then refused until you
name it: `--overwrite Line/Calc`. A tag the controller does not have is added,
with a line that it may have been deleted there.
`--overwrite` never writes over a change that the base says was made on the
controller.

### Online edit of one routine

```bash
naut logix deploy ./line                                # what would go: nothing is sent
naut logix deploy --online ./line                       # the one routine you changed
naut logix deploy --online --routine Line/Calc ./line   # of several, this one
```

On a project with several Logix routines, an online edit sends one routine, whole,
into the running program. It uploads the controller first and makes the same plan
as `write --onto`, with the same `logix-base.json` and the same table. If the
project changed several routines, you name one with `--routine`. The plan lists
every other difference with its reason, and none of them is sent or marked as
settled.

`--online` prints that plan and sends the edit in one run. To read the plan first,
run `naut logix deploy` without a mode: it uploads, prints the same plan and
whether the edit would go, and sends nothing.

The edit is noted in `logix-base.json` just before it goes. If that file is there
and does not read (a merge conflict left in it, say), nothing is sent: repair it
first. If the note says that your version was sent before, by an online edit or by
`write --onto`, and the controller holds the version from before that, either it
never got there or somebody took it back in Studio. nautilus cannot tell which, so
it sends nothing until you name the routine with `--overwrite`. The same goes the
other way round: the controller holds what was sent, and your file is back at the
version from before. You may have taken your edit back, or somebody made the same
change by hand in Studio. A routine that was changed on the controller to something
else is not sent under any flag.

Let one `naut` at a time work in a project directory: two that write
`logix-base.json` in the same moment can lose one of the two notes.

Some changes need a download, and the edit then sends nothing: a new routine, a
block setting your file changed, the generated main routine (which routines run,
and in what order), and every new tag but the one kind below. Download it from the
command line, as
[Download a program of several routines](#download-a-program-of-several-routines)
says.

**A new program tag.** The edit makes a new tag of the routine's own program, one
the routine names, with its initial value, only if Logix's import of that type, in a
routine of that language, has been measured on a controller: so far a BOOL,
SINT, INT, DINT, REAL, LREAL, timer (TIMER) or counter (COUNTER) in a ladder
routine; a BOOL, DINT or REAL in structured text; and a BOOL, a REAL and the tag
of a timer, math, compare, select, one-shot, boolean (AND, OR, XOR, NOT), set or
reset block in a function block diagram. Not a timer instance in structured
text: its preset comes from the call, not from its data, so it would start at 0.
Any other new tag still needs a download. The plan lists each one it
makes under *tags to add* (`made by this edit, := 500`), and a new one-shot bit
with a warning: it starts at 0, so if its condition holds on the first scan, the
edge fires. Never made online: a controller tag, an array, an alias, a constant, a
produced or consumed tag, a tag of a data type or Add-On Instruction, and a tag of
another routine. Those stay listed as not sent, with the reason. A new program tag
with the name of a controller tag is refused when something else in the program
means the controller's (an alias, another routine, a MESSAGE's configuration, a
routine naut cannot read), and when the routine you send read the controller's
tag until now: give the new tag another name, or download. A routine you do not
send counts by its text on the controller, even if its file now declares the
program's tag: that text meant the controller's tag. naut refuses first. Where
it was measured (a routine not sent that writes the controller's tag), Logix
refuses such an import online too, and nothing changes: it does not re-scope a
reference online.

After the import, the new tag must hold what was sent. If a routine writes it, the
value read is printed and not compared, except a preset (`PRE`) that no logic
writes and a function block's input that no wire drives (a math block's
`SourceB`, say). An input a wire drives is printed and not compared. A preset that logic changes otherwise than by a move or an assignment into
`.PRE` (an ADD into it, say) reads as not written, so the result is unknown. The
type must be the one sent in every case: a tag that was there already keeps its
own type and value without a word from Logix. Any other difference makes the result
unknown, naming the tag and both values. If Logix refuses the import and the tag was made all the same, it stays
on the controller, unused until the edit goes, and the edit says so. If you take
the edit back in Studio, the tag stays: the next plan lists the routine as changed
on the controller, makes nothing, and from then on counts the tag as the
controller's, so that deleting it in Studio later reads as a delete. Nothing deletes a tag online: one your project no longer
names stays on the controller, listed as kept.

`target.logix.writes: allowed` is needed, and so is `target.logix.host`. nautilus
reads the controller's change counters before the upload and again just before
the import. If they moved, somebody edited the controller in between, and nothing
is sent. If they cannot be read, nothing is sent either. The controller's serial
is read at both times too: if the comm path reaches another controller by then,
nothing is sent, also without `target.logix.serial`. A change made in the
moment between that second read and the import is not seen.

If Logix answers the import with an error, the controller is uploaded again to see
what it holds. The old routine: the edit did not take, and the note comes out of
`logix-base.json`. The new one: it took all the same, and it is verified like any
other edit, with a warning. Neither, or no upload: the result is reported as
unknown, and the note stays.

Afterwards the controller is uploaded again and compared, whole, with what it
held before plus the one routine. If it matches, the routine is recorded in
`logix-base.json` as held by both sides. If it does not, the result is reported as
unknown. Then run `naut logix deploy ./line`, which changes nothing, and look for
the routine in its list:

- **not listed**: the controller holds your edit. Go on as usual.
- **sent before**: the controller holds the old version. Send it again with
  `--online --overwrite Line/Calc`.
- **changed on the controller**: it holds neither version. Look at it in Studio.

The comparison leaves out tag values and the state of alarm instructions (`In`,
`InFault`, `EnableIn`, `ProgTime`, the alarm count's reset, and the commands that
acknowledge, reset, shelve, suppress, disable or enable), which move while the
program runs. Code nautilus cannot read (FBD connectors) is compared as raw text.

**Source-protected code is not compared.** Nothing but Logix reads it, and Logix
encodes the same code differently in every upload. What stands in the clear is
compared: the name, the header (with an Add-On Instruction's revision and edit
date), the parameters and the texts. The `verified` line names each such part and
says `not by code`. A changed protected routine looks the same in an upload as an
unchanged one, so nautilus reads the change counters once more after the edit. If
they moved by more than one edit does, the result is reported as unknown. If they
did not move, nautilus takes it that nothing else changed. If they cannot be read then, a warning says
`NOT CHECKED`. Encoded text that is missing on one side makes the result unknown
too, and text of another length is a warning, because the code may have changed.

Tried on one emulated ControlLogix 5580 (version 38.11) in Run: a ladder, an ST
and an FBD routine, one after the other, each sent and verified in two to four minutes.

## The loop

```bash
naut check                    # the target's rules, plus everything else
naut test                     # scenarios on the nautilus runtime, virtual time
naut logix deploy             # write, import and build through logixd
naut logix deploy --online    # ...and online-edit the running program
                              #    (needs target.logix.writes: allowed)
naut logix deploy --download  # ...the download's plan: nothing sent
naut logix deploy --download --yes --program-mode --confirm <controller> --plan <token>
                              # ...and download it: stops the controller
                              #    (needs target.logix.downloads: allowed)
naut test --target logix      # the same scenarios on the controller, real time
                              #    (needs target.logix.writes: allowed)
naut logix serve --project .  # live values, set-value, online edit and download in VS Code
                              #    (set-value needs target.logix.writes: allowed)
```

**`naut logix deploy`** writes the project as an L5X, has logixd import
and build it, and then:

- with no flag, stops there and says whether the running controller could
  take the change as an online edit or needs a download (for a project with
  several Logix routines it builds nothing and prints the online edit's plan);
- with `--online` (for a project with several Logix routines, see
  [above](#online-edit-of-one-routine)), replaces the routine's rungs in the running program and
  finalizes them, leaving the controller in its mode. It is refused when
  the tag set changed, because the one-file form creates no tags (an
  online edit of a recorded project can make a new program tag, see
  above); an
  alias moved to another target (`alias:` in `nautilus.yaml`) counts, as
  Studio cannot change an alias online either. It never
  writes a value: what it sends names the tags without their initial
  values, so every tag keeps the value the controller holds. So it is
  also refused when a value the program decides differs from the
  controller's: a ladder timer's or counter's literal preset
  (`PT := T#5S`, `PV := 3`) or a READ/WRITE's message parameters, which
  live in the tag, not in the rung, and a literal preset inside a ladder
  function block (an Add-On Instruction's definition, which no online
  edit changes). The refusal names both values, and you either put
  the controller's value in the source or download. (A preset in ST, or
  one from a variable, is in the logic and goes online as usual.)
  A timer's or counter's preset an operator tuned on the controller (from
  an HMI) is the exception: the plant's value counts. Once a download or
  an online edit of the project is verified, `logix-base.json` records
  each preset the controller then holds at the project's value (commit
  it); a preset the source no longer gives as a literal (a variable sets
  it now) leaves the record. An online edit then judges a preset the two
  sides differ on by that record:
  - the source still says what the record says, the controller does not:
    tuned on the controller. The edit goes and leaves it, and says so in
    one line (`d.PRE: tuned on the controller, from 2000 to 7000: the
    online edit keeps the controller's value`). The record keeps 2000, so
    the next edit says the same, until you put the tuned value in the
    source or download. A download puts the project's preset back.
  - the controller still holds the recorded value, the source does not:
    changed in the source, which only a download carries. Refused.
  - both changed: refused, naming both values.
  - no record of it (a project last sent by an older naut, or a record
    that does not read): refused, as above; nobody can tell who changed
    it. A record that does not read is never written over.
  The record's presets are cleared on disk before a download or online edit
  sends anything, and written again only after the verify. They go back as they
  were only when it is certain the controller holds what it held: a download
  refused before it began (the start state, a keyswitch that kept the
  controller in Run), or an import the editor's session answered with an error
  and then read the routine back unchanged. Any other failure leaves them
  cleared, and says so in one line, and so does one in doubt (OUTCOME UNKNOWN):
  the controller may now run logic that set one, and until a verified download
  or online edit records them again any difference is refused. So a failed
  transfer can leave a changed `logix-base.json` to commit. The record judges the
  source and controller by what it says, so check it out with the source
  it was written for: a record and a source taken back together (a git
  checkout of an older commit) read a value a later download put on the
  controller as tuned there. A
  message parameter, and a preset in a function block's body, are never
  judged by the record: any difference refuses.
  An FBD program goes as an online import of its routine
  (`target.logix` names the `program:` and `routine:`). Beyond the above,
  it is refused, with nothing sent, when the program is an import that
  did not carry every sheet (its header says NOT deployable: the edit
  would delete the sheets kept as comments); when a name the import gave
  a program tag (`MainProgram_PumpOff`) is not exactly one tag on the
  controller (the controller's own tag list decides, so it goes back as
  program tag `PumpOff`); when it names a tag the controller does not
  have in that scope and type, a block the edit adds included, or an
  alias tag; when it names a controller tag its program also has as a
  tag of its own (Logix would bind the program's); when a block it adds
  would use the backing tag of a block in another routine; when it draws
  nothing; and when a stored setting the source states
  (`t : TON := (PT := T#2S)`, an Add-On Instruction instance's
  initializer, or a literal on a call's pin: `t(IN := x, PT := T#2S)`,
  `ADD(a, 5.0)`) differs from the controller's. A setting on a pin a wire
  drives is the wire's, not a setting. After the import the routine is
  read back and compared sheet by sheet. A refusal a download would
  clear says so: `--download` (below) takes an FBD program too.
  Before the import, the edit warns of each timer it wires back in whose
  tag says it was timing when last scanned (`TT` set): on its first scan
  the timer adds all the time since then to `ACC`, so it may be done at
  once and fire what it drives.
  With `target.logix.host` set, the edit also reads the controller's change
  counters before its upload and just before the import, and is refused when
  somebody edited the controller in between. Without a host, or when the counters
  cannot be read at first, it goes, with a line that starts with NOT CHECKED.
- with `--download` alone, prints the download's **plan** and sends
  nothing (below);
- with `--download --yes --confirm <controller> --plan <token>`, downloads
  the project as that plan says, if the manifest allows a download confirmed
  by flags (below). **That
  stops the controller.** The controller must be in Program mode already,
  or pass `--program-mode`. Tag values are kept (below); `--reset-values`
  starts every tag at the project's value instead.

### The download's plan and confirmation

A download stops the controller, so it is never one flag away.
`naut logix deploy --download` without `--yes` builds the project,
uploads what the controller runs, and prints what the download would do:

```text
DOWNLOAD to DemoLine at AB_ETH-1\192.0.2.21 (plan 2ba33c647617e1b0)
  controller: DemoLine, 5069-L310ER rev 38.11, serial 16#0012_3456
  project:    DemoLine, 5069-L310ER rev 38.11
  mode: Run now → Program for the download → it STAYS in Program mode afterwards
  THE CONTROLLER STOPS: the logic stops scanning and every output goes to the state its module's configuration gives Program mode
  I/O modules: none besides the controller's own
  tag values: 1 kept from the controller
  logic: 78 difference(s) from what the controller runs
  downloads confirmed by flags: refused (target.logix.downloads)
  checked again when the download starts, not after its build: an online edit made on the controller in that minute or so is replaced by the download
```

It ends with the command that downloads exactly that plan:
`naut logix deploy --download --yes --program-mode --confirm DemoLine --plan
2ba33c647617e1b0`. `--confirm` is the controller's name as you type it;
`--plan` is the plan's token, and `--yes` needs it: without one the command
sends nothing and exits with status 1, and, for a one-file project with the
name right and a plan that is not refused, it prints the plan and the command
that confirms it. The printed command repeats the project directory,
`--agent` and `--token-file` you gave; it never holds a `--token`, so add that
again. The download uploads the controller again
and refuses, with nothing sent, when the controller no longer matches the
plan: its logic, I/O modules, tag set (names and types) or identity
changed, or the project (its source or `nautilus.yaml`), the options
(`--run-after` included) or whether the controller is running did. Tag
values are not in the token: they move every scan on a controller in
Run, and the plan stays good while they do. Nor is where a rung sits in
the controller's export: blank lines or a longer description leave the
plan alone, while a changed data type or Add-On Instruction definition
does not.

The controller is checked against the plan when the download starts,
and its mode once more after the build, just before anything changes it:
a controller that stopped or started since its plan is refused with
nothing sent. Its logic is not read again after the build, so an online
edit someone makes on it in that minute or so is replaced by the
download; the plan says so.

Before anything is sent, a download is also refused when:

- the controller holds a project with another name than
  `target.logix.controller`, or is another processor type than the
  project's;
- it would remove an I/O module the controller has, because the project's
  `target.logix.hardware` does not list it (pass `--remove-modules` when
  you mean it). Every module is named in the plan: its outputs go to the
  Program-mode state its configuration gives;
- it would replace the configuration of an I/O module the controller has
  with the project's (pass `--change-modules` when you mean it). The plan
  says "CHANGED by the download" and names what changes, controller →
  project: a ConfigTag member (an input filter, the outputs' Program or
  Fault mode states), a connection's RPI, the keying. The comparison is
  `naut logix diff`'s, against the module the writer sends: a hand-made
  CompactLogix 5370 L1 project sends its embedded `Discrete_IO` at Logix
  Designer's defaults, so a controller configured otherwise is a change.
  The comparison leaves out a module's `DataExchangeId` and its input and
  output data (its I/O image, which moves every scan). The download never
  sends the project's I/O image: it keeps the controller's, as it keeps
  tag values, `--reset-values` or not, and the plan says how many it keeps
  ("module I/O data: N kept from the controller"). A module the plan
  adds gets the writer's. For a module the controller has too, an I/O tag
  whose data can't be kept (another data type or revision, or the
  controller exports no data, or no Decorated data, for it) is named on
  its own line, "module I/O data NOT kept", with why, and the download is
  refused unless `--change-modules`. The controller's own Local module isn't compared, and an FBD
  download, built on the controller's own project, never changes a module;
- the project lacks the controller's embedded `Discrete_IO` module (a
  CompactLogix 5370 L1). Logix Designer can't remove an embedded module:
  it adds the module back at its default configuration, over the
  controller's own (input filters, the outputs' Program and Fault mode
  states), so the plan says "RESET to Logix Designer's defaults", not
  "REMOVED", and `--remove-modules` doesn't let it through. Put the
  module in `target.logix.hardware`: export the whole project from Logix
  Designer, its modules included, and re-run `naut logix import`, or add
  it to the hardware configuration by hand when its configuration is the
  one you mean;
- `target.logix.serial` pins the controller's serial number and the one
  at the comm path is another unit, or its serial cannot be read.
  A path that ends at the controller's address (a CompactLogix 5380, an
  Echo emulator) is read with ListIdentity. A path through a bridge
  (`AB_ETH-1\10.0.0.5\Backplane\2`, hops `Backplane\<slot>` and
  `A\<address>`) is read from the controller at its end, through the
  bridge; that needs a `logixd` with `POST /v1/route-identity` and, when
  the agent has a `LOGIXD_COMM_ALLOW`, the whole path in it. (Proven on
  an Echo controller's own backplane slot so far; a separate bridge module
  and `A\<address>` hops are not yet proven on hardware);
- the confirmation is not the controller's name, or there is none: a
  download confirmed by flags always needs it (in the editor, where you
  type the name, a controller already stopped needs none).

### Downloads confirmed by flags

`--yes --confirm <controller>` is a download confirmed by flags: a
script, a pipeline or a recalled shell command can type it. So it needs the
token of a plan an earlier run printed (`--plan`), and it goes only to a controller whose
project allows it, in a line someone reviews:

```yaml
target:
  logix:
    controller: DemoLine
    comm-path: AB_ETH-1\10.0.0.5\Backplane\0
    downloads: allowed          # default: refused
audit:
  path: /var/lib/nautilus/line-audit   # where its audit entries go
```

Without it (or with `downloads: refused`), the download prints its plan
and is refused, with nothing sent and exit status 4. Allowed changes
nothing else: the name and the plan's token are still needed, and every check above still
applies. A `--comm-path` that is not `target.logix.comm-path` is refused
too, also with exit status 4, because the opt-in covers the controller
the manifest names and no other. The same goes for the logixd: when the
manifest sets `target.logix.agent`, a download confirmed by flags goes
through that logixd only, and an `--agent` or `$NAUTILUS_LOGIXD_URL`
naming another is refused with exit status 4. Two identical skids can have
the same controller name and private address behind two sites' logixds;
the manifest's agent decides which one is downloaded to. After the build
and every check, right before the controller is changed, the download
prints

```text
DOWNLOAD CONFIRMED BY FLAGS of DemoLine at AB_ETH-1\10.0.0.5\Backplane\0 via http://10.0.0.20:8188 (target.logix.downloads: allowed)
```

and the plan always says which way the setting is. `naut check` refuses
any other value.

`naut logix download <project.ACD>` reads the same opt-in from
`--project <dir>`: the manifest must name the controller and its comm
path and say `downloads: allowed`. Without `--comm-path` it downloads to
the manifest's path, through the manifest's logixd by default, and, with
`target.logix.serial` set, it reads the controller's serial first and
refuses another unit or a serial it cannot read (exit status 1). It takes
two commands too: see [Restoring a whole project](#restoring-a-whole-project).

#### Checked once more by logixd

Between your confirmation and the download, the file on logixd's machine or
the controller behind the comm path can become another one. So every download,
from the command line and from the editor, sends logixd what its plan was made
on, and logixd compares it right before it changes the controller (new in
v0.24):

- the project's file, by its hash, and that nothing changed the open project
  since;
- the comm path;
- the controller's serial number, vendor and product, the name of the project
  it holds, and whether it runs. On a comm path that ends at its first address
  (a CompactLogix 5380, no `Backplane`), the project's name is not read.

Anything that answers and differs refuses the download, another device at the
end of the path included. What does not answer (an older controller, a path
logixd may not read) refuses nothing: the download goes, and its output names it
as `NOT CHECKED`, for the switch to Program mode and for the download. With a logixd older than v0.24
nothing is compared, and the plan says so.

`naut logix deploy` stops the controller in a step of its own, and the check runs
at both steps. Refused at the first, the controller runs on. Refused at the
second, nothing is downloaded but naut had stopped the controller, and it does
not start it by itself. It says why, and what is known of the controller:

- Another file, or a changed project: **the controller is stopped**, with its
  old program. naut prints the command that puts it back in Run
  (`naut logix mode --yes run <project>`, which needs `writes: allowed`).
- The controller answered that it runs (logixd asks again for about 3 s
  first): somebody may have started it. naut prints the command that reads its
  mode.
- Another controller answers there: look at both, since the one naut stopped may
  still be stopped. naut prints no command, which would go to the other one.

`naut logix download` stops and downloads in one
step, so a refusal there leaves the controller as it was.

Two things the check can't see. logixd reads the controller over a connection
of its own, and the Logix Designer SDK then opens another, so a controller
swapped in the moment between the two is not noticed. And the same controller
with other logic looks the same here: the change counters (`target.logix.host`)
show that.

#### Its audit entry

A download confirmed by flags leaves an entry in the project's audit
journal, the same chained files `naut run` writes and `naut audit verify`
checks. The command writes it itself, so it needs no runtime: a pipeline
or a workstation is enough. The journal is the manifest's `audit.path`,
and a relative path is the working directory's, as it is for `naut run`.
Set an absolute path that outlives the run, never one inside a pipeline's
checkout, which is thrown away.

- With no `audit.path`, or a journal it cannot open (not writable, or held
  by a `naut run` in the same place), the download is refused with nothing
  sent, exit status 4.
- Right before anything changes the controller, the command writes a
  `logix.download` entry whose result is `unknown`. It is on disk before the
  controller is changed, and a journal that will not take it refuses the
  download with nothing sent. The loud line ends with
  `; audit entry <id> -> <journal directory>`.
- When the download ends, a `logix.download.resolved` entry names that
  entry (`detail.resolves`) and says how it ended: `verified` (`naut logix
  deploy`), `downloaded, not verified` (`naut logix download`, which does
  not read the controller back), `refused` (the SDK or logixd refused it before it
  began, and nothing was changed), `not downloaded, the controller is stopped`
  (logixd refused it after naut had stopped the controller for it: the result is
  `error`, with the mode before and after), `not downloaded, after naut had
  stopped the controller` (also an `error`, where the controller runs again or
  another one answers, so the entry has no mode after) or `outcome unknown` (it may have changed the controller). An
  intent that no entry resolves is a command killed while the download
  ran: its outcome is unknown, and the controller should be checked first.
- A download a check refuses before anything is sent leaves one
  `logix.download` entry, result `refused`, with the reason.

Each entry names the controller, its comm path, its serial when it was
read, the plan token (`plan`, the one confirmed with `--plan`, and
`planNow`, this run's), the options, the logixd's URL and the command.
Who ran it is `os:<user>`, plus the pipeline's own variables
(`detail.pipeline`) under GitHub Actions, GitLab CI, Jenkins or Azure
Pipelines. Both are what the machine says, and `detail.identity` says so:
`self-asserted`. The logixd token is never in an entry, nor a password in
a logixd URL.

The command opens the journal for each entry and closes it straight
after, so a `naut run` on the same `audit.path` can start while a download
runs. The journal's directory and files are created readable by their
owner only. Create the directory as the user `naut run` runs as, or give
both users access, so that a pipeline's first download does not lock out
the controller's own journal.

A download from the editor (`naut logix serve`) needs the same setting
(#1795, new in v0.24). You still type the controller's name there, but
anyone who can reach a running `naut logix serve` can script its
plan-and-download requests, so a typed name proves no more than `--yes`
does. Without `downloads: allowed`, the editor's plan says so before you
type anything, and a download is refused with nothing sent:

```text
refusing a download from the editor of DemoLine at AB_ETH-1\10.0.0.5\Backplane\0: target.logix.downloads is not allowed (the default is refused); nothing sent. To let the editor download to this controller, set target.logix.downloads: allowed in the project's nautilus.yaml; every other check still applies
```

The editor's **Put Controller in Run** button is refused the same way.
It is also refused when `target.logix.comm-path` has changed since the
download it follows, and a Run refused with nothing sent can be tried
again once the manifest allows it.
As for a download confirmed by flags, the setting covers the controller
behind the manifest's logixd only. When `target.logix.agent` is set, a
`naut logix serve` started with an `--agent` or `$NAUTILUS_LOGIXD_URL`
naming another logixd is refused too.
`naut logix mode --yes run` reads `target.logix.writes` instead
([below](#writes-to-a-running-controller)).
Serve reads `nautilus.yaml` again for every request, so a change to the
setting takes effect without restarting it. Online edits read
`target.logix.writes`, not this setting.

A download from the editor still leaves the same pair of entries when the
manifest sets `audit.path` (new in v0.24): without one it records nothing
and goes as before. Its `command` is `naut logix serve (editor download)`,
and besides the OS user serve runs as, each entry names the request's
caller (`detail.caller`, the principal the auth: block resolves for the
credential it presented: `anonymous`, `token`, `token:<name>` for a
service token, `user:<name>` or `oidc:<name>`) and address
(`detail.from`). Its source is `ide`.
`detail.confirmedIn` says the name was typed in the editor, as the request
says: nothing on the wire proves a person typed it. A journal the manifest
names that serve cannot open refuses the download, nothing sent, and the
editor's progress shows `audit entry <id> -> <journal directory>` before
anything is sent.

The editor's second confirmation, which puts the controller back in Run
after a verified download (`POST /api/logix/run`), leaves the `logix.mode`
pair `naut logix mode` writes, with the same caller fields and source
`ide`: `mode changed`, `refused` (still in its mode before) or `outcome
unknown` (#1837, new in v0.24).

**Breaking (#1795, v0.24):** a download from the editor, and its **Put
Controller in Run** button, are refused until the project says
`target.logix.downloads: allowed`.

**Breaking (#1758):** a scripted `naut logix deploy --download --yes` or
`naut logix download` that ran before is now refused until its project
says `target.logix.downloads: allowed`. A download confirmed by flags
also needs `--confirm` now, even for a controller already in Program mode,
and, when the manifest sets `target.logix.agent`, goes through that logixd
only: an `--agent` or `$NAUTILUS_LOGIXD_URL` naming another is refused.
It also needs `audit.path` in the manifest, where it records its audit
entry (#1784).

**Breaking (#1986, v0.24):** `naut logix deploy --download --yes --confirm NAME`
without `--plan` no longer downloads. It prints the plan and the command that
confirms it, sends nothing and exits with status 1. A script that downloaded
in one command now takes two: `naut logix deploy --download` for the plan,
then, once someone has read it, the command it ends with.

**Breaking (v0.24):** `naut logix download --yes --confirm NAME project.ACD`
without `--plan` no longer downloads either. It prints what the controller
would lose and the command that confirms it, sends nothing and exits with
status 1. It now refuses a safety controller, and pending online edits unless
you pass `--discard-edits`.

`--program-mode` puts the controller in Program mode as a step of its
own, and reads the mode back. A controller that stays in Run (its
keyswitch in RUN) is refused, nothing downloaded and still running. The
controller stays in Program mode after the download; `--run-after` puts
it back in Run once the download is verified, and only if it was in Run
before. It reads the mode back: a controller still in Program after it
is reported as stopped, never as back in Run. Without `--plan`, `--yes`
downloads on the plan the same run makes and prints. A build (`naut logix deploy` with no flag) prints the same plan,
with any refusal in it.

**Edits since the upload.** With `target.logix.host` set (the address
`naut logix serve` reads live values at), a download reads the
controller's change counters before its upload and again just before it
changes the controller: an online edit or a download made in between
refuses it, nothing sent, since the download would replace that change.
The counters count only when the controller answering at the host has the
vendor and serial of the controller the comm path reaches (read through a
bridge too, as for `target.logix.serial` above), and every counter
answers. Otherwise the plan says
`NOT CHECKED for edits since the upload`, and why, before you type the
name. A plan that said they are checked never confirms a download that
cannot read them.

**An FBD program's download** is built on the controller's own project:
its upload is copied at download time, the routine imported into the copy
(an overwrite import), and the copy built and downloaded, through the same
plan, confirmation and verify. Every tag value is kept as of the upload,
except the stored settings the source states (`t : TON := (PT := T#5S)`,
a literal on a block's pin), which the plan lists one by one; the I/O
configuration never changes. The import would reset every tag it names,
its external access and description too, so each one carries the
upload's own tag, whole, with only those settings changed. The plan's
token covers each of those settings with the controller's value of it: a
setting an HMI writes between the plan and the download makes the plan
stale. Before anything is sent, the built copy is read back and
compared with the upload, and the download is refused, every difference
listed by name, on any change the plan does not list: logic outside the
routine, a tag's data beyond the planned settings (an integer must match
exactly), a tag's attributes, description or comments, a new tag's
value that does not read back, a data type, Add-On Instruction or
module. After the download, the verify checks the settings too. It is
also refused, nothing sent, for a controller with no project to build on,
`--reset-values` (the values come from the upload), a program the
controller does not have, a tag the routine retypes or names as an alias,
an Add-On Instruction or data type the controller lacks or defines
otherwise, a new tag of a type whose data is not measured yet (state no
value for it, or create it on the controller first), and a setting whose
place in the tag's packed data is not known (a `BOOL` pin's, an Add-On
Instruction's parameter: keep the controller's value in the source).

#### Restoring a whole project

`naut logix download <project.ACD>` sends a Logix Designer project as it
is: a backup, or one made in Studio. Nothing on the controller is kept, so
it goes in two commands (new in v0.24):

```bash
naut logix download --project line backup.ACD
naut logix download --yes --program-mode --project line --confirm DemoLine --plan 9c938026f3647f31-tqch6c backup.ACD
```

The first uploads the controller, prints the plan and sends nothing (exit
status 2). The plan names the controller (name, processor, serial, mode) and
the file, and then what the download does: what only the controller has and
**loses** (tasks, programs, routines, tags, types, modules), what the file has
otherwise, the online edits pending on the controller, the tags that are
forced, and how many tags differ in their value alone. Every tag starts at
the file's value. An export does not say whether forces are enabled, and the
plan says so. It ends with the second command.

Source-protected code can't be read, and Logix can encode the same code
differently in another export. So the plan compares what stands in the clear (the
header with a block's revision and edit date, its parameters, its texts) and
counts the rest: `source-protected: 3 on both sides, whether their code is the same
can't be told`. A change to such code after the plan shows in the token only when the
header changes with it, and otherwise in the change counters (`target.logix.host`).

The plan also keeps what is on the controller now, as an ACD with its values,
and prints where: `$XDG_STATE_HOME/nautilus/<project>/logix-before/`
(`~/.local/state/...` without that variable), or the directory `--keep` names.
The second command keeps a fresh one right before it sends, says where it is
when it ends, and sends nothing when it can't write it. It ends with
the command that plans putting that file back.

The token (`--plan`) holds for 15 minutes, and only for this file, these
options and the controller as the plan read it: its logic, modules, tag set,
pending edits, forces, identity, and whether it runs, never a tag's value. With
`target.logix.host` set it also covers the change counters, which are read once
more just before the send. `--yes` without `--plan`, or with a token that no longer holds, prints the
new plan and its command, sends nothing and exits with status 1.

The plan is refused, and no token lets it through, when:

- the controller, or the file, is a safety project: use Logix Designer;
- the file is for another processor (a controller with no project is asked for
  its own), or `target.logix.serial` pins another
  unit;
- online edits are pending on the controller, unless you pass
  `--discard-edits`;
- the controller holds a project of another name than the file's, unless you
  name it with `--replaces NAME`. This also lets a file of another name go to
  the controller your `target.logix.controller` names.

A controller with no project has nothing to lose: the plan says so, and its
token still covers the file and the unit. This case has not been tried on a
real controller, and the plan says that too.

When the controller's mode can't be read, the plan tells you to take it that it
runs and stops. If it can be read before the send and the controller runs, the
download is refused and you plan again.

It needs `--project <dir>`: a project whose `target.logix` names the
controller (`controller:` is the ACD's name, `comm-path:` is where it goes; a
`--comm-path` is refused when it is not the target's) and says
`downloads: allowed`. Without one it is refused, nothing sent, exit status 4.
The controller stays in Program mode afterwards, and this command does not
read it back.
A download call that fails is **OUTCOME UNKNOWN**: the controller may hold
part of the project and be stopped in Program mode, so check what it runs
before anything else. Only two failures are certain: the SDK's refusal of a plain download to a
controller in Run (no `--program-mode`), which changed nothing, and logixd's when the file or the
controller is [no longer the plan's](#checked-once-more-by-logixd), which
downloaded nothing but may come after naut had stopped the controller.

Every path ends by uploading the controller's program again and comparing
its logic with what was sent (`naut logix drift --logic`). `--keep DIR`
keeps the generated L5X, the built ACD and the before/after uploads.

### Writes to a running controller

An online edit and a mode change act on a controller that is running.
They go only to a controller whose project says so:

```yaml
target:
  logix:
    controller: DemoLine
    comm-path: AB_ETH-1\10.0.0.5\Backplane\0
    writes: allowed             # default: refused
```

The setting covers:

- the editor's online edit (`naut logix serve --project`, a save while
  online), and `naut logix deploy --online`;
- `naut logix push --comm-path ... --project <dir>`, with `--finalize` or
  without: an online push needs `--project`, whose manifest names the
  controller;
- `naut logix mode --yes run|program|test`, which needs the project:
  `naut logix mode --yes run <project-dir>`, or `--comm-path <path>
  --project <dir>`;
- a tag value written to the running controller (new in v0.24): a
  set-value from the editor's live values, the Live Values panel or a
  mimic, through `naut logix serve --project` (a serve without
  `--project` is read-only), and `naut test --target logix`, whose tests
  write each input's seed and every `given` value. These go over
  EtherNet/IP to `target.logix.host` (with `slot` and `port`), not
  through logixd, and only to that controller: a serve at another
  `--host`, `--slot` or `--port`, or a manifest with no `host`, is
  refused. Serve reads the setting again at each write.

It is independent of `target.logix.downloads`: a download, its
Program-mode step and the editor's Run button after it are that
setting's. Reading the controller (its mode, `drift`, `upload`, the
editor's online view, live values) needs neither.

Without it (or with `writes: refused`), the write is refused before
anything is asked of the controller, with exit status 4 (409 in the
editor):

```text
refusing an online edit of DemoLine at AB_ETH-1\10.0.0.5\Backplane\0: target.logix.writes is not allowed (the default is refused); nothing sent. To let nautilus change the program this controller runs, set target.logix.writes: allowed in the project's nautilus.yaml
```

A tag value is refused the same way, the editor showing the message:

```text
refusing a write of Speed to DemoLine at 10.0.0.5 slot 0: target.logix.writes is not allowed (the default is refused); nothing sent. To let nautilus write tag values to this controller, set target.logix.writes: allowed in the project's nautilus.yaml
```

As for downloads, the setting covers the controller the manifest names:
a `--comm-path` that is not `target.logix.comm-path` is refused, and when
the manifest sets `target.logix.agent`, so is an `--agent` (or
`$NAUTILUS_LOGIXD_URL`, or `naut logix serve --agent`) naming another
logixd. When the manifest sets `audit.path`, each refusal leaves one entry
there, result `refused`: action `logix.edit` for an online edit,
`logix.mode` for a mode change, `tag.write` for a refused `naut test
--target logix`. `naut logix deploy` with no flag ends with
a line saying whether `--online` would go:
`online edits: refused (target.logix.writes)`. In a project with several Logix
routines it says the whole refusal, also for a `--comm-path` or an `--agent` the
setting does not cover.

Tag values are journalled there too, and a write is not sent without its
entry:

- Through `naut logix serve --project`, every set-value the setting
  refuses, and every one sent, is a `tag.write` entry: who asked, through
  what, the value before and the value written, and whether the
  controller took it.
- A set-value goes only when the journal can be opened for its entry.
  When it cannot (another process holds it, such as a `naut run` with
  the same `audit.path`), the write is refused with 503 and nothing is
  sent. The answer names no path; serve's stderr says why.
- If the journal fails after the controller took the write, the editor
  is told that the write went through and its entry was not written
  (500), and serve prints the entry on its stderr. A retry sends the
  same value again and may leave one entry for the two sends.
- An allowed `naut test --target logix` run is one `tag.write` entry,
  written before anything is: one per value would put a disk sync in
  every timed step. A journal that cannot take it refuses the run.

An online edit the setting allows leaves a pair in that journal, as a
download does (new in v0.24): a `logix.edit` entry, result `unknown`,
written right before the import, and then a `logix.edit.resolved` entry
saying how it ended: `verified`, `refused` (nothing was sent) or `outcome
unknown`. For `naut logix push`, which reads nothing back, it says
`imported, not verified`. A push's `--finalize` goes in the same call as
the import, so it is inside the pair. A push that fails after its intent,
even when the SDK itself refused it, is `outcome unknown`: one call that
fails part way can leave rungs on the controller. Each entry names the controller, its
comm path, the program and routine, and how many rungs and differences
the edit carries (never the source). From the editor it also names the
request's caller and address, with source `ide`. An edit that fails before
the import is one `logix.edit` entry, result `refused`. A save that
changes nothing leaves no entry. A journal the manifest names that cannot
take the intent refuses the edit, with nothing sent.

The editor reads the setting again at each save. With it refused, serve
opens no online session ahead of an edit; a session it holds from before
the setting changed is closed at the next save (it goes offline and
releases the project: every edit was finalized when it was made, so
nothing is sent).

**Breaking (#1795, v0.24):** online edits from the editor and from `naut
logix deploy --online`, `naut logix push --comm-path` and `naut logix
mode` changes are refused until the project says
`target.logix.writes: allowed`; `push` and `mode` need the project to
name the controller. The shortest working form for a mode change is
`naut logix mode --yes run <project-dir>`.

### What a download does with tag values

A download replaces the controller's whole project, its tag data with it.
So before the build, `naut logix deploy --download` uploads the running
controller and writes its current values into the project, and the
download carries them: setpoints, counts and recipe data the plant has
changed survive. Tag by tag:

| the tag | after the download |
|---|---|
| on both sides, same name and scope (controller, or the same program), same type and dimensions | **the controller's value** |
| a structure (UDT) or Add-On Instruction instance whose type is defined the same on both sides | **the controller's value**, every member |
| a `TIMER` or `COUNTER` | the controller's accumulator and status bits; **the preset is the project's**, because a literal `PT := T#30S` is code and a changed one must take effect |
| an Add-On Instruction instance whose block body has a timer or counter with a changed literal preset (`t1:TON(PT := T#5S)` → `T#2S`) | **the controller's parameters**; its locals (timers, counters, the rest) **start at the new definition**, reported (`MainProgram.dly: parameters kept, locals start at the new definition (Delay's local t1.PRE 5000 → 2000)`). The controller exports an instance's locals only in a packed form, so the new preset cannot be put in alone. The block's inputs are rewritten by its call every scan anyway, so what this keeps is mostly its outputs |
| an Add-On Instruction input the call leaves out, where the running rungs pass a literal and the controller holds that literal (nautilus before #1977 wrote a 0 there) | **the project's value**, reported (`MainProgram.h1.Wait: 0 → 1500`). Where it is not certain that the rung wrote it (somebody tuned it, two calls pass different literals, or the call may not be scanned every scan: behind a contact, after a jump, in a routine nothing calls), the controller's value stays, reported with why. An instance that is another block's local keeps its value, since naut cannot read it there; where the old body of that block passed it a literal and the new one leaves the input, the plan names it (`Outer's local inner.N may hold 0, …`), and only this first download can: set it in Studio, on the instance, or give the tag a new name, so that the whole instance starts at the project's values (the download removes the old tag) |
| an instance of a source-protected block that uses a block whose literal preset changed | **the controller's value**, whole, reported (`MainProgram.p: kept as the controller has it; the source-protected Prot uses Delay's local t1.PRE 5000 → 2000, and naut cannot tell which preset the instance runs with`): the protected definition decides where its locals start, so check it in Studio |
| type, dimensions or the type's definition changed | the project's initial value, reported (`SpareSP: DINT → REAL`) |
| a constant in the project | the project's value |
| only in the project | the project's initial value, reported as new |
| only on the controller | gone (the download removes it), reported |

The deploy prints the outcome before the build (`tag values: 11 kept from
the controller, 1 reset to the project's value (SpareSP: DINT → REAL), 1
new (NewSP)`), and a build without `--download` prints what a download
would do. The values are the controller's at the upload, about half a
minute (the import and build) before the controller stops: a value the
program changes in that window is not carried. A changed `init:` in
`nautilus.yaml` does not override a kept value, since the controller's
value wins; use `--reset-values` (or change the tag's value live) when the
project's value must win. An online edit writes no tag data: it names each
left-out input that keeps an old rung's literal, and once it has replaced
that rung a later download keeps the value too, so write the value, or
download instead of editing online. A ladder timer becoming an ST one changes its
type (`TIMER` → `FBD_TIMER`), so it starts fresh.

`naut logix mode [--yes run|program] <project-dir>` reads or changes the
controller's mode. With a project directory whose manifest sets
`audit.path`, a change leaves a `logix.mode` entry (result `unknown`)
before the controller is asked, then a `logix.mode.resolved` entry:
`mode changed`, `refused` (the SDK said no and the controller is still in
its mode before) or `outcome unknown` (#1795, new in v0.24). Each names
the controller, its comm path, the mode before and the mode asked for. A
command that fails before the intent (the agent cannot be reached, say)
leaves one `logix.mode` entry, result `refused`. A journal it cannot write
refuses the change, nothing sent. A relative `audit.path` is the working
directory's, not the project directory's, as for `naut run`. Without
`audit.path` nothing is recorded. Reading the mode records nothing, and
needs no project: `--comm-path` alone reads it. A change needs the project
and `target.logix.writes: allowed`
([below](#writes-to-a-running-controller)). `naut logix write program.ld` writes the L5X without
logixd, for inspection: for a project's task program it is what deploy
would send, and its flags override the manifest.

**`naut test --target logix`** runs the project's
[acceptance tests](https://github.com/joyautomation/nautilus/blob/main/docs/testing.md#against-a-logix-controller) against the controller over
EtherNet/IP: `given` writes go to the controller, `advance:` is wall time,
and `until`, `hold` and `always` are checked on every poll. A timing
assertion is only as sharp as one poll plus one scan, so give a timer's
`near` that much tolerance. REAL on the controller is 32-bit; compare with
`near`. A one-scan pulse can fall between polls, so latch it if a test
needs to see it.

## From the editor

With `naut logix serve --project .` running and `nautilus.runtimeUrl`
pointing at it, the loop never leaves VS Code. The server serves the
controller's live values (hover, the Live Values panel, the rung overlay)
and takes deploys from the editor through the same logixd agent the CLI
uses; the editor only asks it.

In a project whose `nautilus.yaml` has a `target: logix` section, a ladder
or ST program shows two commands, in the editor title bar and the command
palette:

- **nautilus: Push Online Edit to Logix Controller** (the cloud-upload
  button). The same as `naut logix deploy --online`: the routine's rungs
  are replaced and finalized in the running controller, which keeps its
  mode. It sends the open buffer, unsaved edits included. The first edit
  after the server starts opens an online session (upload, open, go
  online: about a minute); every edit after that is a rung import and a
  verification, about two seconds. The presets and message parameters
  it compares are the controller's as of that upload. It reads the
  controller again (about a minute) before refusing an edit over one, and
  before comparing a preset that logic on the controller sets with a
  MOVE (a preset from a variable, which an earlier edit may have added or
  removed); a plain edit stays at about two seconds. A preset tuned on
  the controller, with the source still at the recorded value, is kept
  as on the command line, without reading the controller again, and the
  edit's progress and result say so in one line. Each edit reads
  `nautilus.yaml` again: after a change there (an alias moved, a tag
  retyped), the session opens again with it. A preset changed
  from an HMI during the session is seen when the session reads the
  controller again. **nautilus: Download Program to
  Controller** does the same thing on a Logix server.
- **nautilus: Download Project to Logix Controller** (in the title bar's
  `…` menu). The same as `naut logix deploy --download`, plan first, and
  like it, it needs `target.logix.downloads: allowed` in
  `nautilus.yaml` (see "Downloads confirmed by flags"). A
  modal says the download **stops the controller**, that tag values are
  kept (the rule above) and that it leaves the controller in Program
  mode; **Show the Plan…** builds the project and opens the plan (above)
  beside the editor, with nothing sent. A plan the server refuses stops
  there. Otherwise you type the controller's name to go ahead (Esc
  cancels); a controller in Run is switched to Program mode first. After
  a verified download of a controller that was in Run, a second modal
  offers **Put Controller in Run**. The setting
  `nautilus.logix.resetValuesOnDownload` makes the download start every
  tag at the project's value, as `--reset-values` does, and the modal says
  so. The summary says how many values were kept and which tags were
  reset. The server re-reads `nautilus.yaml` for the
  download, so new tags go with it. The summary comes as soon as the
  download is verified; the server then opens the online session again
  (about a minute, in the output channel), so the next online edit is
  warm. An edit pushed meanwhile waits for that session and says so.
  A download that finds the controller is not as its plan said (its
  mode, logic or tags changed since) is refused with nothing sent, and
  the notification offers **Show a New Plan…**: the plan is made again
  and you confirm what it says. The old plan is never resent.

### Push one routine of several

In a project with several Logix routines (`target.logix.programs`), **Push Online
Edit to Logix Controller** is in the title bar of every ladder, ST and FBD routine
the project records, in the text and the diagram editor. It pushes the routine you
are in, by the same plan and checks as `naut logix deploy --online` (see
[Online edit of one routine](#online-edit-of-one-routine)), in two steps:

1. **The plan.** If a file of the project is not saved, the editor offers **Save and
   Plan**: the plan compares the project on disk. It then uploads the controller
   (about a minute), and opens the plan beside the editor: the routine that would
   go, and everything else that differs and is *not* sent. Nothing has been sent.
2. **The push.** Choose **Push**, and that plan is sent: the import, then an upload
   that compares the whole controller. It takes two to three minutes, each step in
   the notification. The controller stays in its mode.

The question is always asked, also with `nautilus.confirmControllerWrites` off: the
plan is the only place that says what stays behind.

What you push is the plan you read. If the project, `logix-base.json` or the
controller changed since, or the plan is older than 10 minutes, nothing is sent and
the editor offers **Plan Again…**. A plan is sent once. One edit runs at a time; a
second one is refused while it does.

You can close VS Code or lose the connection while the edit runs. Once the import
has begun, the server finishes it, verifies it and records it in `logix-base.json`.
The next window on that project says how it ended.

The editor does not overwrite. What needs `--overwrite` is refused with the command
to run. **Download Project** is refused as well: download such a project from the
command line.

### Download a program of several routines

```sh
naut logix deploy --download .              # the plan; nothing is sent
naut logix deploy --download --yes --program-mode --confirm NAME --plan TOKEN .
```

The download goes onto the controller's own project. nautilus uploads it, copies it,
imports every routine your project changed into the copy, builds it and reads it back.
Only then does it download. Afterwards it uploads again and compares. What your
project does not carry stays as the upload has it: other routines, tags, definitions
no program uses, I/O modules.

The plan says what goes and what stays, and the price of a download: every tag goes
back to its value at that upload, so what the process moved since (totals, counts)
is lost. The upload may be at most 15 minutes old when you confirm and again right
before the send; otherwise plan again. Open connections drop, the controller stops,
and the prescan runs when it goes back to Run. A block setting on a tag that no
changed routine names goes with a routine that names it, sent as the controller has
it, and the plan says which one.

The confirming command plans again from its own upload. If that plan is not the one
you confirmed, nothing is sent and it says to plan again. `logix-base.json` changes
only for what was sent; commit it.

Nothing is sent, and the reason is named, for:

- anything that refuses `naut logix write --onto`, and an item that differed at the
  import (a download would replace it);
- a new tag that no routine of the download names;
- an alias tag whose import is not measured: one of a produced or consumed tag,
  a block instance, a MESSAGE or a program parameter that a changed routine
  names, and one of an I/O point with comments of its own;
- an alias tag of another program with comments of its own, when a changed
  routine names its target: the import would lose them;
- a new alias tag of a tag or a module that the controller does not have and the
  download does not add. A member, a bit, an element or a point that does not
  exist is not checked here: Logix's build fails on it, and nothing is sent either;
- an alias tag (`alias:`) moved to another target: change it in Studio and import
  again;
- a definition no program uses that a write of the whole project refuses (its
  source edited since the import, say);
- `--yes` without the plan's `--plan` token: plan first;
- pending or test edits, forced values, or a safety controller;
- change counters that cannot be read or that moved, or another controller at the
  comm path (the serial is read for the plan and again just before the send);
- a controller with no project, `--reset-values` and `--routine`. `--overwrite`
  names a routine changed on both sides, as for an online edit.

Not checked, and the plan says so: whether forces are enabled, the fault log, and
anything naut cannot read and has no bytes of to compare. Source-protected code
goes back as the copy that the plan's upload made. Its name, header and parameters
are compared before and after the download, its code is not.

### While a deploy runs

Both commands show the deploy's progress in a notification and in the **nautilus
Logix** output channel as it happens, and end with what happened: verified
or not, rungs replaced, the controller's mode, and the whole time you
waited (an online session opening included). A refusal is shown as the server words it.
A change an online edit cannot carry (new tags, a routine the controller
does not have) offers **Download Project…**.

Closing the tab, or losing the connection, does not stop a deploy that
has begun to write to the controller: the download or the online import,
and the verify after it, run to their end (only the server's 15-minute
limit stops them), and the journal records how it really ended. Before
that first write, closing the tab stops the deploy and nothing changes.
When nautilus itself stops (Ctrl-C on `naut logix deploy`, a killed
`naut logix serve`), `logixd` still runs a write it has started to its
end, but nothing verifies or journals it: check the controller as above.
A deploy that fails after the write began (that limit, an agent that
stopped answering, a verify that could not read the controller or found
it different) is answered **OUTCOME UNKNOWN**: the controller may hold
the new program. Check what it runs before anything else: `naut logix
deploy` without `--online` or `--download` compares it with the project
and changes nothing. The next online edit opens its session again and
reads the controller first. A deploy that verified but could not read the
controller's mode after the write is still a success, with a warning
(`modeWarning` on the `done` line, `warning` on the journal entry):
check whether the controller is in Run, above all after **Switch to
Program Mode and Download**.

Live values keep streaming through both: they are polled over
EtherNet/IP, separately from the deploy. If nothing answers at
`nautilus.runtimeUrl`, the commands offer to start `naut logix serve
--project` in a terminal. That terminal needs `NAUTILUS_LOGIXD_URL` (or
`target.logix.agent`), as the CLI does.

An agent that wants a token is asked for it: when compare, pull, plan, online
edit or download is refused, the extension asks once, keeps the token in VS
Code's secret storage by the agent's URL, and uses it from then on. For a
plan or deploy it starts `naut logix serve` again with the token (a serve you
started yourself, you stop first). A plan then goes on by itself; a push or
download is never resent for you, so run the command again. **nautilus: Forget Logix Agent Token** removes it.
`NAUTILUS_LOGIXD_TOKEN`, when VS Code is started with it set, wins and nothing
is asked.

The server answers these commands on `POST /api/logix/deploy`:
`{"mode": "online" | "plan" | "download", "source", "baseHash",
"programMode", "resetValues", "removeModules", "changeModules", "confirm",
"plan"}`. A
`plan` answers with a `done` event carrying the `plan` (its `token`,
the controller, the mode, the modules, `refused`), its `lines` and the
name to `confirm`, and sends nothing. A `download` must carry `confirm`
(the controller's name as typed) and `plan` (the token reviewed); an
older extension's `"yes": true` alone is refused, saying to update the
extension. A download's `done` event carries `valuesKept` and the
`resets`. `POST /api/logix/run` puts the controller back in Run, only
right after a verified download that found it in Run; with an `auth:` block
it needs the `deploy` permission, as the download does. The deploy answer is a stream of JSON lines (`progress` events, then
`done` or `error`; an `error` with `"outcome": "unknown"` failed after
the write to the controller began, and is journalled `unknown`). Only
one deploy runs at a time. The server needs
`--project`; without it, it serves live values only.

On a project with several Logix routines, `GET /api/program` lists them in
`programs` and answers for one with `?pou=<its PROGRAM name>`; `planEdits: true`
says a push takes two requests. `{"mode": "online-plan", "source"}` sends nothing
and ends with a `done` event carrying the plan's `lines` and `plan` (`token`,
`routine`, `refused`). `{"mode": "online", "source", "plan": "<token>"}` sends that
plan. Both find the routine by the `PROGRAM` name in `source`, or by `"routine":
"Line/Calc"`. A 409 with `saveFirst` means `source` is not what the file on disk
says; one with `planAgain` means the plan no longer holds. `lastEdit` on `GET
/api/program` says how the last push of that routine ended (`ok`, `failed` or
`unknown`) and for which `plan`, for a client that lost the answer. A push without
a plan, as an extension from before this sends it, is refused with nothing sent,
and so is `PUT /api/program`. Planning and sending both need the `deploy`
permission.

Every online edit from the editor checks `target.logix.serial`, when it is set: for
a project of one routine as the online session opens and again before each edit, for
one of several before the plan and before the push.

## What it does not do yet

- **One controller family, one revision verified, no real hardware yet.**
  Every behaviour test ran on an emulated 5580 at v38 on FactoryTalk Logix
  Echo. Other revisions and families are expected to work but are not yet
  in a test matrix. The project's controller module (`Local`) is Logix
  Designer's own for the ControlLogix 5580 (1756-L8xE), CompactLogix 5370
  (1769-L30ER to 1769-L36ERM), CompactLogix 5370 L1 at v38 (1769-L16ER-BB1B,
  L18ER-BB1B, L18ERM-BB1B and L19ER-BB1B, with their embedded `Discrete_IO` module) and
  CompactLogix 5380 (5069-L306ER to 5069-L3100ERM) processors, and a
  project written for a 5069-L320ER, a 1769-L33ER or a 1769-L16ER imports
  in Logix Designer v38. A 5370 L1's hardware configuration must include
  its embedded `Discrete_IO` module (an import of the controller has it);
  without it, Logix Designer adds the module at its defaults, and the
  write and `naut check` warn (`logix/local-module`). For any other
  processor (a 5370 L1 at another revision, a 5370 L2, a 5480, a safety
  controller, a 5570) it is
  the 1756-L85E's with only the catalog number changed; `naut logix write`
  and `naut logix deploy` say so, and Logix Designer will likely refuse
  the project, unless the project has a hardware configuration
  (`target.logix.hardware`), whose own `Local` module is used instead.
- **One task, one program.** Multi-task projects and SFC are not in the
  subset; an FBD program goes routine by routine, into the controller's own
  project.
- **Not everything IEC 61131-3 has.** Strings only as [Strings](#strings)
  says; no unsigned, bit-string,
  `LINT` or `LTIME` types; no `TP`, `CTD`, `CTUD` or edge-trigger
  instances; no `MIN`, `MAX`, `LIMIT`, `SEL`, `MUX` or `ATAN2` in ST; no
  user FUNCTIONs; no arrays of your own function blocks (arrays of
  timers and counters are fine); in ST, an Add-On Instruction's input is
  a tag or a number, not an expression. A conversion the controller would
  compute differently, and an integer `/` whose quotient meets a REAL,
  are refused. Each is a [check-time
  diagnostic](#rejected-at-check-time-by-name) that names the rule.
- **The numbers are the controller's.** A REAL is 32 bits on the
  controller and 64 in nautilus, so compare REALs with `near`. A REAL out
  of range for the integer it is stored into wraps silently on the
  controller, where nautilus faults the scan. An integer store wraps at its
  declared width on both.
- **The hardware configuration comes from Logix Designer.** The writer
  carries an exported `<Modules>` section; it does not create a module from
  a description (catalog number and slot) yet, so a new module is added in
  Logix Designer and exported. With a hardware configuration, the
  controller's own module is the configuration's, not the writer's.
- **A download keeps values only for tags it can match.** A renamed or
  retyped tag starts at the project's value, and the values are the ones
  uploaded about half a minute before the controller stops. There is no
  warm download: it still stops the controller. An online edit keeps every
  value and does not stop anything, but cannot add tags.
- **Serve notices changes by the controller's change counters.** (New after
  v0.24: v0.24 and earlier releases do none of what follows.) It reads
  them every five seconds. After any download or online edit, from the
  editor, a terminal or Logix Designer, it reads the controller's tags
  again and shows the new ones by itself, and VS Code
  [offers to pull](/guides/logix/#changed-in-studio-5000) what the project did
  not deploy. A changed tag value, a timer preset too, is no change of
  logic and moves no counter; presets the source states are compared on
  their own and shown
  [quietly](/guides/logix/#presets-changed-on-the-controller). A `naut logix deploy` in a terminal is known
  as the project's own only when it runs as the same user on the same
  computer as serve; from elsewhere the offer comes too, and the pull then
  finds nothing to take. What was changed while serve was not running is not
  offered: serve starts from what the controller holds then, so pull after a
  restart if in doubt. A controller that does not answer for the counters
  is served without this: the gateway page says so, and a tag Logix
  Designer added needs a restart of serve.
- **Import is not complete.** A rung with no nautilus form stays a
  comment and is reported; a CIP Generic `MSG` that a rung
  sends, and the byte-buffer copies that feed it, stay refused.
- **No runtime parity promise.** The subset is the set of constructs whose
  behaviour on both runtimes has been checked by running the same
  scenarios on each. Anything outside it is refused, not approximated.

### Licensing

Read the Studio 5000 SDK licence for yourself. As we read it, it does not
prohibit headless or CI use, but each concurrent user of a logixd agent
needs their own SDK activation, and the SDK may not be offered as a hosted
service: run logixd on your own licensed machine for your own team, and
**do not host a logixd agent for other people.**

The commercial licence terms that bear on building a product on the SDK
(the automation-interface and pooling clauses) are not settled.
