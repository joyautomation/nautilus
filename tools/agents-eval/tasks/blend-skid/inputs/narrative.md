# Blend Skid BK-3: control narrative

Revision A. Synthetic example for evaluation; no real site.

## 1. Process

BK-3 blends two liquid ingredients in tank TK-301, heats the blend with a
steam jacket while an agitator mixes it, and transfers the finished batch to
the next process. One batch at a time.

- LT-301 measures tank level (0-100 %). LSL-301 is a low-level switch; its
  contact opens on low level, so its input is TRUE while the level is above
  the low point. LSHH-301 is a high-high level switch, TRUE at high-high.
- TT-302 measures tank temperature (32-250 degF).
- Ingredient A enters through inlet valve XV-311 and ingredient B through
  XV-312. FT-311 and FT-312 measure their flows (0-200 gpm). A valve is open
  when its command is TRUE.
- M-321 is the agitator: a run command and a running feedback from its
  starter.
- TCV-331 is the jacket steam valve, a 0-100 % position output.
- XV-341 is the drain valve and P-342 the transfer pump. They run together
  to transfer or to drain the tank.
- The panel has Start, Hold, Abort and Alarm Reset push buttons, an
  emergency stop circuit (input TRUE while healthy) and an alarm beacon,
  XA-301.
- FT-341, PT-331, the valve open limits and the P-342 running feedback are
  for display only; the program does not use them.

The I/O list (io-list.csv) gives every field signal and its rack address. The
analog cards scale to engineering units: the controller sees %, degF, gpm and
psi, never mA.

## 2. Batch sequence

**R1** One batch runs through these steps, in order. The program starts in
Idle with every output off.

- **R1.1** Idle. Pressing Start (`StartPB`) while the emergency stop circuit
  is healthy starts a batch: both dose totals (R2) clear and the sequence
  moves to Dose A. Start does nothing in any other step except to resume a
  held batch (R3.2).
- **R1.2** Dose A. XV-311 opens until the ingredient A total reaches
  `DoseA_SP` (default 50 gal), then closes and the sequence moves to Dose B.
- **R1.3** Dose B. XV-312 opens until the ingredient B total reaches
  `DoseB_SP` (default 30 gal), then closes and the sequence moves to Heat and
  Mix. The agitator runs from the start of Dose B (R1.4, R1.5).
- **R1.4** Heat and Mix. The agitator runs and the steam valve is controlled
  (R4). Once TT-302 first reaches `HeatTempSP` (default 150 degF) the blend
  is held at temperature for `SoakTimeSP` (default 60 s); the hold time is
  measured from that first moment and does not restart if the temperature
  later dips. When it has run, the sequence moves to Transfer.
- **R1.5** Transfer. The agitator keeps running; XV-341 opens and P-342 runs
  until the low-level switch reports low level (LSL-301 FALSE). Then both stop
  and the sequence returns to Idle.
- **R1.6** `BatchCount` goes up by one for each batch that completes the
  transfer. An aborted batch (R3.4) is not counted.
- **R1.7** `BatchStep` shows the active step: 0 Idle, 1 Dose A, 2 Dose B,
  3 Heat and Mix, 4 Transfer, 5 Abort drain (R3.4).

## 3. Totalizers

**R2** Dose totals.

- **R2.1** `DoseA_Gal` adds FT-311's flow, converted from gpm to gallons, for
  as long as XV-311 is commanded open. `DoseB_Gal` does the same with FT-312
  and XV-312. A total does not change while its valve is closed, whatever its
  flow meter reads.
- **R2.2** Both totals clear when a batch starts (R1.1) and keep their
  values after it ends, until the next one starts.

## 4. Hold and abort

**R3** Hold and abort.

- **R3.1** Pressing Hold (`HoldPB`) during Dose A, Dose B, Heat and Mix or
  Transfer holds the batch (`HoldActive`). While held, both inlet valves,
  the drain valve and P-342 are closed or off, the steam valve is at 0 %, the
  sequence does not move to its next step, and the hold time of R1.4 stops
  counting. The agitator keeps running if the step called for it. Totals keep
  their values.
- **R3.2** Pressing Start while held resumes the batch from where it was.
- **R3.3** Hold does nothing in Idle or during the abort drain.
- **R3.4** Pressing Abort (`AbortPB`) during any step of a batch, held or
  not, moves the sequence to the abort drain: inlets closed, steam valve at
  0 %, agitator off, XV-341 open and P-342 running, until the low-level
  switch reports low level (LSL-301 FALSE). Then it returns to Idle without
  counting the batch (R1.6). Abort clears the hold.

## 5. Heating

**R4** Steam control.

- **R4.1** In Heat and Mix, when steam is permitted, the steam valve position
  follows one PI controller on TT-302 with setpoint `HeatTempSP`: below the
  setpoint the valve opens further, above it the valve closes. The position is
  never below 0 % or above 100 %. Tuning is left to commissioning; start from
  a gain of 2 %/degF and an integral time of 40 s.
- **R4.2** Outside Heat and Mix the steam valve is at 0 %.
- **R4.3** Steam is permitted only while the agitator's running feedback
  (`M321_Running`) is TRUE, the agitator has not failed (R5.2), the level
  (LT-301) is at or above `MinHeatLevelSP` (default 20 %), the batch is not
  held (R3.1), the emergency stop circuit is healthy (R5.3) and there is no
  over-temperature alarm (R4.4). When it is not permitted, the steam valve is
  at 0 %.
- **R4.4** If TT-302 is above `OverTempSP` (default 180 degF) for 2 s,
  `OverTempAlm` latches and steam is not permitted until it is reset.

## 6. Interlocks

**R5** Interlocks.

- **R5.1** While the high-high level switch (`LSHH301`) is TRUE, and after it
  has tripped until `HighHighAlm` is reset, both inlet valves are closed.
  `HighHighAlm` latches at once when the switch trips.
- **R5.2** If the agitator has a run command and `M321_Running` has not come
  on within 5 s, the run command drops and `AgitatorFailAlm` latches. The
  agitator is not commanded again until `AlarmReset` is pressed.
- **R5.3** While the emergency stop circuit is open (`ESTOP_OK` FALSE), every
  valve is closed, the pump and agitator are off and the steam valve is at
  0 %. The batch is frozen as if held: it does not move to its next step and
  the hold time stops counting. It carries on when the circuit closes. The
  abort drain also stops while it is open, and an abort still takes effect.

## 7. Alarms and beacon

**R6** The beacon XA-301 is on while any latched alarm (`HighHighAlm`,
`AgitatorFailAlm`, `OverTempAlm`) is on.

**R7** `AlarmReset` clears each latched alarm whose condition has cleared.
`HighHighAlm` clears only while `LSHH301` is FALSE and `OverTempAlm` only
while TT-302 is at or below `OverTempSP`; `AgitatorFailAlm` clears on reset.
An alarm whose condition is still present stays latched.

## 8. Operator interface

The HMI will read and write these tags. Use exactly these names.

| Tag | Role | Type | Default | Meaning |
|---|---|---|---|---|
| `DoseA_SP` | setpoint | REAL | 50.0 | ingredient A dose, gal |
| `DoseB_SP` | setpoint | REAL | 30.0 | ingredient B dose, gal |
| `HeatTempSP` | setpoint | REAL | 150.0 | heat-up temperature, degF |
| `SoakTimeSP` | setpoint | REAL | 60.0 | hold time at temperature, s |
| `MinHeatLevelSP` | setpoint | REAL | 20.0 | lowest level steam may run at, % |
| `OverTempSP` | setpoint | REAL | 180.0 | over-temperature trip, degF |
| `BatchStep` | state | INT | 0 | 0 Idle, 1 Dose A, 2 Dose B, 3 Heat and Mix, 4 Transfer, 5 Abort drain |
| `DoseA_Gal` | state | REAL | 0.0 | ingredient A in this batch, gal |
| `DoseB_Gal` | state | REAL | 0.0 | ingredient B in this batch, gal |
| `BatchCount` | state | DINT | 0 | completed batches |
| `HoldActive` | state | BOOL | FALSE | batch held by the operator |
| `HighHighAlm` | state | BOOL | FALSE | latched alarm |
| `AgitatorFailAlm` | state | BOOL | FALSE | latched alarm |
| `OverTempAlm` | state | BOOL | FALSE | latched alarm |

Field signals keep the names in the I/O list.
