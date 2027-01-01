# Structure warnings

A ladder, FBD or SFC program that compiles can still draw as a knot. The
editors lay every diagram out from the text, so the text's structure alone
decides whether the diagram reads: a rung with three levels of nested
branches, an FBD statement nested four calls deep, or a chart whose
transitions all say `State = 2` is a correct program and a bad drawing.

`naut check` reports these shapes as **structure warnings**. Each has a
stable rule ID, a message that says what to write instead, and a position:

```
interlocks.ld:9:8: warning: rung r3 has no comment: write why the rung exists after its name, RUNG r3 (* … *), or in a // note on the line above — the reason, not a list of the contacts [LD005]
control.fbd:3:1: warning: this statement nests blocks 4 deep (the limit is 2): give the inner results named wires, one block per line (hiLevel = GE(Level, HighLevelSP)), and pass the wire names [FBD001]
```

They are warnings: `naut check` still exits 0, and the program runs. The
VS Code extension shows the same warnings as you type, from the language
server, with the rule ID as the diagnostic's code. They appear in the
Problems panel and on the rung, network or step in the diagram editors.
Treat them as bugs. Every project under `examples/` and every `naut new`
scaffold passes with none, and a test keeps it that way.

The rules are deterministic and cheap: one parse of the file, no
compilation. Each rule was chosen to be precise, so it fires on a shape
that draws badly or hides the logic, not on a matter of taste. Rules that
could not be made precise are listed under
[considered and left out](#considered-and-left-out).

## Ladder

| ID | Fires when | Write instead | Threshold |
| --- | --- | --- | --- |
| **LD001** | One BOOL is driven by `( X )` (or `( P X )` / `( N X )`) coils on more than one rung, or twice on one rung, or by a plain coil and a `( S X )` / `( R X )` latch. A coil counts wherever it sits: at the rung's right end, mid-rung or in a branch leg. Two plain coils: the later one overwrites the earlier every scan, so the earlier rung is dead logic. A plain coil after the latch overwrites it, so the latch never holds. A latch after the plain coil overrides the coil's result while its rung is true (`( R X )` forces X off, `( S X )` forces it on), and the coil writes X again next scan, so it still never latches. The message says which of these the rungs' order gives. A rung kept as Logix text (`@logix verbatim`, see the ladder page) counts as a writer of each operand it lists, so a coil on one of them is reported too, once, naming that rung. `(* @allow logix/verbatim-rung: … *)` on the POU switches off only that finding, never the refusal of the rung. | One rung per BOOL: OR the conditions there (for a later reset, put its condition into the coil's rung as a negated contact), or compute each into its own BOOL and OR those. A latch is a `( S X )` / `( R X )` pair and nothing else. | none |
| **LD002** | Branches nest deeper than the limit: `[ a [ b \| c ] \| d ]` is 2 deep. | Compute the inner branch into a named BOOL on its own rung (`PumpPermissive`) and use that BOOL as one contact. | `max-branch-depth`, default **1** |
| **LD003** | A rung has more condition elements in series than the limit. A branch counts as its longest leg, and coils do not count, mid-rung ones included. | Compute part of the condition into a named BOOL on its own rung. | `max-series`, default **6** |
| **LD004** | The same contact (plain, negated or a comparison) is on every leg of a branch, and it can move out without changing the program: `[ a /Stop \| b /Stop ]`. | Put it once, in series, before the branch: `[ a \| b ] /Stop`. Or after it, when the legs start with a block: `[ t1:TON(PT := T#5S) a \| b a ]` is `[ t1:TON(PT := T#5S) \| b ] a`. | none |
| **LD005** | A rung has no comment: neither `RUNG name (* … *)` nor a `//` note on the line above its `RUNG` header (blank lines between are fine). A note further up, inside the previous rung's body, is that rung's note. An `@allow` pragma in the header is not a comment. | Say why the rung exists, not which contacts it has. | none |
| **LD006** | A comparison contact `GT`, `GE`, `LT` or `LE` has a numeric literal argument other than 0, 1 or -1: `GT(Level, 90.0)`. | A setpoint tag (`role: setpoint`, with `init:` and `desc:`) or a named `VAR CONSTANT`: `GT(Level, HighLevelSP)`. | none |

LD004 leaves out edge contacts (`+X`, `-X`) and blocks. Each occurrence of
one is its own instance with its own state, so factoring it out would
change the program. A common contact also moves only past plain and
comparison contacts: in `[ a t1:TON(PT := T#5S) | t2:TON(PT := T#1S) a ]`,
`a` comes before a timer on one leg and after one on the other, so no
single place keeps the program and the rung is not reported.

LD006 leaves out `EQ`/`NE` (a mode or state compare, `EQ(Mode, 2)`, is not
a threshold), zero in any spelling, the integer literals 1 and -1 (a count
compare: `GE(Count, 1)` is `GT(Count, 0)`, "at least one"), and TIME
literals (`PT := T#5S` in the block that times it reads fine). A real
`1.0` is reported: it is a threshold like any other.

LD005 is the most opinionated rule. A rung such as `RUNG reset` with
`ResetPB ( Fault_Reset )` explains itself to most readers, and a project
that would rather not comment rungs like that switches LD005 off for the
whole project:

```yaml
check:
  disable: [LD005]
```

The examples keep it on, so every rung there says why it exists.

Ladder findings point at the rung's name on its `RUNG` line.

## Function Block Diagram

| ID | Fires when | Write instead | Threshold |
| --- | --- | --- | --- |
| **FBD001** | One statement nests blocks deeper than the limit. `AND(OR(a, b), c)` is 2 deep. An FB call counts as a level, so `t1(IN := AND(OR(a, b), c))` is 3. A wire name counts as nothing, and `NOT` is pin negation, not a block. | Name the inner results, one block per line: `hiLevel = GE(Level, HighLevelSP)`, then pass `hiLevel`. | `max-nesting`, default **2** |
| **FBD002** | A network with no title holds four or more statements and more than one function. That is either the statements before the first `NETWORK` line (or a body with none) or an untitled `NETWORK`. Functions are the separate pieces of logic: statements joined by a wire, by an FB instance's pins, or by a variable one statement assigns and another reads (`Scaled := MUL(Level, 2.0)` then `Valve := GE(Scaled, SP)` is one function). Two statements that only read the same input are not joined. | Start each function with its own `NETWORK 'what it does'` line, so it draws as its own titled band. A body that is one function needs no title, because the POU's name is its title, and a network of three statements or fewer reads without one. | none |
| **FBD003** | A comparison block `GT`, `GE`, `LT` or `LE` has a numeric literal argument other than 0, 1 or -1. | A setpoint tag or a named `VAR CONSTANT`, as LD006. | none |

Only `.fbd` files get the FBD rules. A ladder file compiles through an FBD
netlist, but that netlist is the compiler's, and the ladder rules judge
the text you wrote.

## Sequential Function Chart

| ID | Fires when | Write instead | Threshold |
| --- | --- | --- | --- |
| **SFC001** | A transition's whole condition compares a variable with a constant (`State = 2`, `Step <> 3`, `Mode = Mode#Fill`, `SeqStep = 'Fill'`), **and** the `ACTION`s of the same chart assign that variable two or more different constants (`State := 1;` … `State := 2;`). That is a CASE state machine drawn as a chart: every transition shows `State = n`, and the real conditions hide in the actions' IFs. | The process condition in the transition (`LT101_Level >= FullSP`, `Fill.T >= T#30S`), outputs driven by step associations (`N FillReq;`), and no state variable. | none |
| **SFC002** | A step is named for its number: `S1`, `s_2`, `Step3`. | Name it for the process state (`Idle`, `Fill`, `Heat`), which is what the chart shows. | none |

SFC001 needs the chart to step the variable through constants itself. These
are data the sequence branches on, not a hidden state machine, and are not
reported:

- an operator's `Mode` setpoint, or another program's state, which the
  chart does not write;
- a snapshot latched once, such as the recipe a batch starts with
  (`P1 LatchRecipe;` doing `Recipe := RecipeReq;`, then
  `TRANSITION ToB FROM Idle TO ChargeB := Recipe = 2;`);
- a counter (`Pass := Pass + 1;`, then `Pass = 3`);
- a variable the actions set to one constant only, such as a reset to 0.

## Thresholds and switching rules off

A project changes the thresholds, or switches rules off, in `nautilus.yaml`:

```yaml
check:
  disable: [LD005]      # rules not reported in this project
  max-series: 6         # LD003
  max-branch-depth: 1   # LD002
  max-nesting: 2        # FBD001
```

A field left out keeps its default. An unknown rule ID or a negative
threshold is a manifest error. `naut check` and the editor both read this
section.

`disable:` also takes a warning `naut check` says about the project as a
whole, by its ID (no pragma reaches one, except `tags/declared-unbound`, `tags/time-bare-number` and `sparkplug/member-unread`, below). It switches off every warning of
that ID, so one like `driver/warning` or `wiring/warning` silences all of its
kind. It never switches off an error. The IDs:

`agents/stale`, `alarms/ack-link`, `alarms/warning`, `auth/warning`,
`cameras/warning`, `checkout/warning`, `comms/untyped-input`,
`devices/command-tags-migrate`, `devices/no-alarms-section`,
`devices/tags-mode-event`, `devices/twin-write`, `diagram/empty-chart`,
`driver/peer-tls`, `driver/send-budget`, `driver/shared-host`,
`driver/warning`, `hmi/render-warning` (every `render/` rule, below), `hmi/stale-build`, `hmi/warning`,
`instances/no-alarms-section`, `manifest/first-task-name`, `mimics/warning`,
`opcua/anonymous-writes`, `opcua/writable`, `plant/asset-base`, `plant/no-alarms`,
`plant/warning`,
`redundancy/lease`, `retain/global-instance-unkept`, `retain/unkept`,
`scenes/warning`, `sim/screen-not-judged`,
`sparkplug/member-unread`, `sparkplug/writable`, `sparkplug/write-grant-missing`, `streams/warning`,
`substitutes/ack-unread`, `tags/alias-undelivered`, `tags/declared-unbound`,
`tags/output-untyped-maybe`, `tags/time-bare-number`,
`tags/written-undeclared`,
`tests/skip-expired`, `wiring/expr-shadows-tag`,
`wiring/retained-memory-unkept`, `wiring/warning`.

`plant/asset-base` warns that an asset type's `base:` is ignored: it names
the type itself, or a type that has a `base:` of its own. A base is one level.
It can also be switched off in that asset type file:
`# (* @allow plant/asset-base: why *)`.

`tags/time-bare-number` warns of a manifest `init:` that gives a `TIME` (a
tag, a member, an element, or an input or output of your own function block) a
bare number under 1000: `TravelTime: 10` is 10 milliseconds, not 10 seconds.
A built-in block such as `TON` is not warned of. Write the unit (`10s`,
`T#10s`, `10ms`), or on a tag with `min`/`max`, which takes no unit, the
milliseconds (`10000`). Or keep
the number and say so on the tag's entry with
`# (* @allow tags/time-bare-number: why *)`, as below. A number of 1000 or more
(a recipe step of `90000`) is read as the milliseconds it says, silently.

`sparkplug/member-unread` warns of a tag a [Sparkplug host](https://nautilus.joyautomation.com/guides/sparkplug-host/#what-the-site-has-__reported-and-__reportedgood)
writes to a member of a template that no struct tag reads: the site's value
never comes back, so `<tag>__ReportedGood` stays `FALSE`. Bind the whole
template metric to a struct tag in the Sparkplug manifest, or say why not on
the written tag's entry with `# (* @allow sparkplug/member-unread: why *)`, as below.

`tags/declared-unbound` can also be switched off for one tag. A tag is used,
and not warned of, when a program, a screen or an alarm names it, or
`opcua.writable` or `sparkplug.writable` opens it to an outside writer. For a
tag used some other way, such as an output an operator writes over the HTTP
API, put the pragma in a YAML comment on the tag's entry (in `nautilus.yaml`
or a tag file), directly above it (no blank line between) or at the end of its
line; the comment starts with the pragma, and says why:

```yaml
tags:
  - { name: Horn, role: output, type: BOOL } # (* @allow tags/declared-unbound: an operator sounds it over the API *)
```

One POU opts out of a rule with an `@allow` pragma: a comment in its
header, next to its description, naming the rule IDs and, after them, why.

```
FUNCTION_BLOCK VendorSequence
(* @allow LD003 LD005: the vendor's rungs, kept as imported *)
VAR_INPUT …
```

The pragma covers the POU it is written in, from its `PROGRAM` or
`FUNCTION_BLOCK` line to its `END_` line, and no further. One written above
the first POU covers the whole file. One written in a rung's header covers
that rung only:

```
  RUNG trip (* @allow LD006: the OEM's trip point, fixed by the vendor *)
    GT(Level, 95.0) ( Trip )
```

The header is the `RUNG` line and, when its comment runs over several
lines, every line of that comment: a pragma after the comment on its last
line, or nested inside it, is still that rung's. One on a line of its own
below the header covers the POU.

The rule IDs come first, separated by spaces or commas. A colon, or the
first word that is not shaped like a rule ID, ends the list and starts the
reason. An ID that is not a rule, such as a typo (`LD0O5`), switches
nothing off, and `naut check` reports it as a warning that names it,
tagged `[@allow]`. That warning cannot be disabled: fix the typo.

A pragma with no reason after its IDs still works, and `naut check` warns
about it (`lint/allow-no-reason`, at the pragma's line), in ladder, FBD, SFC
and ST files alike. Write why: `(* @allow LD003: the vendor's rungs *)`. `check:
disable: [lint/allow-no-reason]` switches that warning off.

Prefer fixing the structure. A pragma is for code you do not own, or for a
rule that truly does not fit, and the reason belongs in it.

### How a screen looks: `render/`

The warnings from rendering the screens in a browser each have an ID, taken by
`disable:` like the ones above:

| ID | The screen |
| --- | --- |
| `render/sideways` | scrolls sideways on a phone |
| `render/below-fold` | has controls or text below a desktop window |
| `render/drawing-scrolls` | has a drawing that runs past the bottom of the window |
| `render/small-drawing` | has a mimic scaled down too far to read |
| `render/outside-drawing` | draws shapes far outside their drawing |
| `render/contrast` | has text that is hard to read against its background |
| `render/small-text` | draws text under 12 px |
| `render/overlap` | draws text over other text |
| `render/pipe-through-text` | runs a pipe through a label |
| `render/crossed-pipe` | has a pipe passing under a stack of others |
| `render/unrouted-pipe` | has a routed pipe with no way round, drawn straight |

`hmi/render-warning` switches all of them off at once. A render error
(`hmi/render-error`, `hmi/render-failed`) can't be switched off.

To keep one on a single screen, say so in that screen's own file, with the
reason. In a `+page.svelte`:

```svelte
<!-- (* @allow render/sideways: the trend table is scrolled on purpose *) -->
```

The `<!-- -->` keeps it off the screen. A project with no `hmi/` app, where each
mimic is a screen, says it in the `*.mimic.json` instead, which can't hold a
comment, as a list:

```json
{ "allow": ["render/small-drawing: read on the wall display only"] }
```

An allow with no reason still takes effect and warns
(`lint/allow-no-reason`). One that switches nothing off, because of a wrong ID
or a mimic in a project with its own app, warns too (`render/allow-unused`).
`disable:` takes both.

A screen naut generates itself (`/diagnostics`, the asset pages) has no file:
use `disable:`.

## Imported ladder

`naut logix import` carries the vendor's rungs across as they were
written: two coils on one tag, literal trip points, rungs with no comment.
So that an imported project checks clean, the import writes one line above
the `PROGRAM` (or `FUNCTION_BLOCK`) of every ladder file it creates: a
file-wide pragma for every ladder rule, naming the export it came from.

```
(* @allow LD001 LD002 LD003 LD004 LD005 LD006: imported from Line.L5X by `naut logix import`; delete this line to lint it *)
PROGRAM MainProgram
```

Delete the line when you start to own the routine, and `naut check` lints
it like any other. The pragma is a comment, so `naut logix write` leaves it
out of the L5X. Imported ST routines get no pragma, because the structure
rules do not cover ST.

## Considered and left out

These were candidates and are not rules, because they would fire on
programs that are fine:

- **An SFC step with no actions.** Wait steps have none, and neither do
  the steps that wait at a simultaneous convergence (`ChargeADone` in
  `examples/batch-skid`) or for an operator's confirm. The chart shows what
  the process is waiting for, and that is the point of the step.
- **One variable feeding many FBD blocks.** Reading the same tag in many
  places is ordinary. The diagram gives each network its own copy of the
  variable box, so the crossing wires the AGENTS.md investigation saw came
  from nesting and missing networks, which FBD001 and FBD002 catch.
- **Magic numbers everywhere.** Scaling factors (`DIV(dt, 60.0)`), clamps
  (`LIMIT(0.0, x, 100.0)`), PID limits and mode codes are constants by
  nature. Only an ordering comparison against a literal (LD006, FBD003) is
  reliably a threshold someone will want to tune.
- **Rung and wire names such as `r1` and `w1`.** An unnamed rung already
  gets a generated name, and short wire names are often clear in context.
  Step names are different: they are the chart's content, so SFC002 checks
  them.
