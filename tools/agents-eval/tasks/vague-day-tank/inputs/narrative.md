# Caustic Day Tank DT-2: control narrative

Revision B, from the operations group. Synthetic example for evaluation;
no real site.

## 1. What it is

DT-2 is the caustic day tank. It is about 3 m tall and holds the caustic
the dosing skid draws on. A fill valve, XV-201, lets caustic in from the
bulk tank. A transfer pump, P-201, sends caustic on to the dosing skid.
LT-201 measures the level (the I/O list gives its span). There are two
level switches, LSL-201 (low-low) and LSHH-201 (high-high), a panel with an
Auto/Manual selector, Start and Stop push buttons for the pump, a pump hand
switch, an alarm reset push button and an alarm beacon, XA-201.

The I/O list (io-list.csv) gives every field signal. The tank itself is
simulated when the program is tested; the program must not simulate it.

## 2. Operator interface

| Tag | Role | Type | Default | Meaning |
| --- | --- | --- | --- | --- |
| `FillStart` | setpoint | REAL | | level at which the fill valve opens |
| `FillStop` | setpoint | REAL | 80.0 | level at which the fill valve closes |
| `PumpStopLvl` | setpoint | REAL | 15.0 | the pump stops when the level falls to this |
| `LevelHiAlm` | setpoint | REAL | 2.7 | high level alarm |
| `HiLevelAlm` | state | BOOL | false | high level alarm active |
| `LT201_Fail` | state | BOOL | false | level transmitter failed |
| `HHTrip` | state | BOOL | false | high-high level trip |
| `LSLTrip` | state | BOOL | false | low-low level trip |

## 3. Filling

**R1** In Auto the tank fills from the bulk tank.

- **R1.1** The fill valve opens when the level has fallen to `FillStart`.
- **R1.2** It stays open until the level reaches `FillStop`, then closes.
- **R1.3** In Manual the fill valve stays closed.

## 4. Transfer pump

**R2** In Auto the operator starts and stops the pump from the panel.

- **R2.1** A press of `StartPB` starts P-201 and it keeps running after the
  button is released. A press of `StopPB` stops it.
- **R2.2** To keep the pump from running dry, it stops when the level falls
  to 10 %.

## 5. Alarms and trips

**R3** The high level alarm (`HiLevelAlm`) is active while the level is at
or above `LevelHiAlm`. The alarm raises the beacon, XA-201.

**R4** `LT201_Fail` is TRUE while LT-201 reads below -2 % (a broken wire,
see the I/O list). The beacon sounds while it is TRUE.

**R5** When LSHH-201 goes TRUE, `HHTrip` is set and the beacon sounds. The
trip stays set until `AlarmReset` is pressed with LSHH-201 FALSE.

**R6** When LSL-201 goes TRUE, `LSLTrip` is set and the beacon sounds. P-201
never runs while LSL-201 is TRUE. `AlarmReset` clears `LSLTrip` once LSL-201
is FALSE again.

## 6. Manual

**R7** In Manual (`AutoSel` FALSE) the operator runs P-201 with the pump hand
switch (`P201_Hand`): the pump runs while the switch is TRUE, regardless of
the level, so that the tank can be emptied for maintenance. `StartPB` and
`StopPB` are ignored in Manual.
