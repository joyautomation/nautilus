## This project targets Allen-Bradley Logix

`target: logix:` is in `nautilus.yaml`, so `naut check` holds every program to
what the Logix writer can express, and a program it cannot write is an error
now, not a failed download. **This section overrides the language table below
where they differ.** Check as you go: `naut check` already runs the target's
rules.

| You want | Logix | Write it as |
| --- | --- | --- |
| a sequence, phases, a batch (the table says SFC) | **no SFC** (`.sfc` is refused: "SFC comes later") | a state machine in ST: one BOOL or DINT step tag per step, `IF`/`ELSIF` or `CASE` on it, transitions that set the next step. The sequence **asks** (`ReqFill`); an `.ld` decides |
| a PID loop (the table says FBD `PID`) | **no PID block**, in FBD or ST (`type PID is not in the Logix v1 subset`) | arithmetic you write: error, proportional + integral with the integral clamped, output clamped to `CV_MIN`..`CV_MAX`, in ST; or a `FUNCTION_BLOCK` in `lib/` (it becomes an Add-On Instruction) |
| timers, counters, edge detection | `TON`, `TOF`, `CTU` (FBD also: `TONR`, `R_TRIG`, `F_TRIG`, `SR`, `RS`) | as usual |
| types | `BOOL`, `SINT`, `INT`, `DINT`, `REAL`, `LREAL`, `TON`, `TOF`, `CTU`, library `STRUCT`s and enumerations (as `DINT`), user blocks | nothing else: no `STRING`, no user `FUNCTION` (inline it) |

Declare every FBD block instance in the header (`VAR hiTmr : TON; END_VAR`) so
it has a backing tag. Ladder (`.ld`), structured text (`.st`) and FBD (`.fbd`)
are the only languages the Logix writer takes.
