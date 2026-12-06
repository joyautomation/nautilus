# Transfer Tank TK-1: control narrative

Revision A. Synthetic example for evaluation; no real site.

## 1. Process

TK-1 is a transfer tank. Water enters through the inlet control valve
LCV-101 (0-100 % open) and leaves through a downstream outlet whose demand
the controller does not control.

- LT-101 measures the tank level, 0-100 %.
- FIT-102 measures the outlet flow demand, 0-100 % of full outlet flow.
- LSHH-101 is the high-high level switch, TRUE at or above 95 % level.
- The panel has an Auto/Manual selector (`AutoSel`, TRUE = Auto), an alarm
  reset push button and an alarm beacon, XA-101.

The I/O list (io-list.csv) gives every field signal. The tank itself is
simulated when the program is tested: it moves LT-101 and LSHH-101 from the
valve position and the outlet demand. The program must not simulate it.

More valve opening raises the level; more outlet demand lowers it. The
loop therefore holds the level by opening the valve more when the level is
below setpoint (reverse acting).

## 2. Operator interface

| Tag | Role | Type | Default | Meaning |
| --- | --- | --- | --- | --- |
| `LevelSP` | setpoint | REAL | 60.0 | level setpoint, % |
| `LevelKp` | setpoint | REAL | 2.0 | proportional gain |
| `LevelKi` | setpoint | REAL | 0.05 | integral gain, repeats per second |
| `ManOut` | setpoint | REAL | 0.0 | valve position in Manual, % |
| `DevBand` | setpoint | REAL | 5.0 | deviation alarm band, % |
| `LevelSP_Eff` | state | REAL | 60.0 | the setpoint the loop uses (R7) |
| `LevelDevAlm` | state | BOOL | false | level deviation alarm |
| `HiHiTrip` | state | BOOL | false | high-high level trip |
| `LT101_Fail` | state | BOOL | false | level transmitter failed |

## 3. Level control

**R1** In Auto the controller holds the level at the setpoint with a PI loop
using `LevelKp` and `LevelKi`.

- **R1.1** The valve position (`LCV101_Out`) stays within 0-100 %.
- **R1.2** Starting from an empty-ish tank the level reaches the setpoint
  and stays there, also after the outlet demand changes: no standing offset.

**R2** In Manual (`AutoSel` FALSE) `LCV101_Out` equals `ManOut`, limited to
0-100 %.

**R3** Changing mode never bumps the valve.

- **R3.1** Switching Manual to Auto continues from the valve position the
  operator had, then the loop takes over smoothly: the valve does not step.
- **R3.2** In Manual the loop is not running: leaving Manual for Auto must
  not need the operator to match anything.

**R7** The setpoint used by the loop (`LevelSP_Eff`) is `LevelSP` limited to
10-90 %.

## 4. Alarms and trips

**R4** `LevelDevAlm` comes on when the level has been more than `DevBand`
away from `LevelSP_Eff` for 10 seconds, in Auto. It latches: it stays on
when the level returns, until `AlarmReset` is pressed with the level back
inside the band.

**R5** When `LSHH101` is TRUE the valve is closed (0 %) in every mode and
`HiHiTrip` latches. It clears when `LSHH101` is FALSE and `AlarmReset` is
pressed. While `HiHiTrip` is on the valve stays closed.

**R6** A transmitter failure is `LT101` below -2.0. While it lasts
`LT101_Fail` is TRUE, the valve is closed (0 %), in every mode. When the
signal returns `LT101_Fail` clears by itself and the loop resumes in Auto.

**R8** `XA101` is on while `LevelDevAlm`, `HiHiTrip` or `LT101_Fail` is on.
