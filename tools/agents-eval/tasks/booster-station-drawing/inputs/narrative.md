# Booster Station BS-1: control narrative

Revision B. Synthetic example for evaluation; no real site.

## 1. Process

BS-1 is a duplex booster pump station that raises water from a suction main
into a higher-pressure distribution zone. Two identical end-suction pumps,
P-201 and P-202, each driven by a variable-frequency drive (VFD), take
suction from a common suction header and discharge into a common discharge
header.

- PT-101 measures suction header pressure (0-100 psi).
- PT-102 measures discharge header pressure (0-150 psi).
- FIT-103 measures discharge flow (0-1000 gpm). It is for display only.
- PSL-104 is a suction low-pressure switch. Its contact opens on low
  pressure, so its input is TRUE while suction pressure is healthy.
- Each pump has a Hand-Off-Auto selector on the panel, a VFD running relay
  and a VFD fault relay. The controller gives each VFD a run command and a
  speed reference in Hz.
- The panel has an emergency stop circuit (input TRUE while healthy), an
  alarm reset push button and an alarm beacon, XA-105.

The I/O drawing (io-drawing.md) shows every field signal. Analog cards scale to
engineering units: the controller sees psi, gpm and Hz, never mA.

## 2. Modes

**R1** Each pump's Hand-Off-Auto selector decides its mode.

- **R1.1** In Off (neither Hand nor Auto), the pump's run command is off and
  its speed reference is 0 Hz.
- **R1.2** In Hand, the pump runs at the hand speed (`HandSpeedSP`,
  default 45 Hz), whatever the duty logic says. Hand still obeys the
  emergency stop (R7) and the pump's own fault (R6), but not the pressure
  protections (R4, R5): an operator in Hand is watching the pump.
- **R1.3** In Auto, the duty logic (R2, R3) decides whether the pump runs.

## 3. Duty control

**R2** Pressure control.

- **R2.1** The station is enabled by the operator (`StationEnable`,
  default TRUE). While enabled and not tripped (R4, R5, R7), the lead pump
  in Auto runs continuously.
- **R2.2** The speed of every pump running in Auto follows one PI
  controller on discharge pressure, with setpoint `DischargeSP` (default
  80 psi). Below setpoint the speed rises, above it falls. Tuning is left to
  commissioning; start from a gain of 0.5 Hz/psi and an integral time of
  10 s.
- **R2.3** A pump running in Auto never gets a speed reference below 30 Hz
  or above 60 Hz. A pump that is not running in Auto or Hand gets 0 Hz.
- **R2.4** If discharge pressure stays more than 10 psi below `DischargeSP`
  for 30 s while the lead pump has a run command, the lag pump (if in Auto and available)
  starts too. The lag pump stops again once discharge pressure has been
  more than 5 psi above `DischargeSP` for 60 s.

**R3** Lead and lag.

- **R3.1** One pump is lead, the other lag. `LeadPump` (1 = P-201,
  2 = P-202) shows which. On first start P-201 is lead.
- **R3.2** Each time the station stops (a pump in Auto had a run command,
  and now no pump in Auto has one, for any reason), the lead passes to the
  other pump, so the next start uses the other pump and both wear evenly.
- **R3.3** A pump is available when it is in Auto, not faulted (R6) and not
  failed to run (R6). If the lead pump is not available, the other pump, if
  available, runs in its place as soon as the lead becomes unavailable.
  `LeadPump` need not change when this happens.

## 4. Protections

**R4** Low suction pressure.

- **R4.1** If PT-101 is below `LowSuctionSP` (default 20 psi) for 5 s, or
  PSL-104 opens (at once), every pump in Auto stops and `LowSuctionAlm`
  latches.
- **R4.2** Pumps in Auto may run again only when PT-101 has been above
  `LowSuctionResetSP` (default 30 psi) for 30 s and PSL-104 is closed. They
  restart by themselves; the alarm stays latched until `AlarmReset` is
  pressed with the condition clear.

**R5** High discharge pressure.

- **R5.1** If PT-102 is above `HighDischargeSP` (default 130 psi) for 2 s,
  every pump in Auto stops and `HighDischargeAlm` latches.
- **R5.2** Pumps in Auto stay stopped until `AlarmReset` is pressed while
  PT-102 is below `HighDischargeSP`.

**R6** Pump faults.

- **R6.1** A pump whose VFD fault relay is on gets no run command, in Auto or
  Hand.
- **R6.2** If a pump has a run command and its running relay has not closed
  within 10 s, the run command drops and `P201_FailToRun` (or
  `P202_FailToRun`) latches. A pump that failed to run is not available
  until `AlarmReset` is pressed.

**R7** Emergency stop.

- **R7.1** While the emergency stop circuit is open (`ESTOP_OK` FALSE),
  every run command is off and every speed reference is 0 Hz, in every mode.
  Pumps in Auto restart by themselves when it closes; pumps in Hand restart
  when it closes.

## 5. Alarms and beacon

**R8** The beacon XA-105 is on while any latched alarm (`LowSuctionAlm`,
`HighDischargeAlm`, `P201_FailToRun`, `P202_FailToRun`) is on, or while
either VFD fault relay is on.

**R9** `AlarmReset` clears each latched alarm whose condition has cleared.
An alarm whose condition is still present stays latched.

## 6. Operator interface

The HMI will read and write these tags. Use exactly these names.

| Tag | Role | Type | Default | Meaning |
|---|---|---|---|---|
| `StationEnable` | setpoint | BOOL | TRUE | station enabled for automatic duty |
| `DischargeSP` | setpoint | REAL | 80.0 | discharge pressure setpoint, psi |
| `HandSpeedSP` | setpoint | REAL | 45.0 | speed of a pump in Hand, Hz |
| `LowSuctionSP` | setpoint | REAL | 20.0 | low suction trip, psi |
| `LowSuctionResetSP` | setpoint | REAL | 30.0 | low suction recovery, psi |
| `HighDischargeSP` | setpoint | REAL | 130.0 | high discharge trip, psi |
| `LeadPump` | state | INT | 1 | 1 = P-201 lead, 2 = P-202 lead |
| `LowSuctionAlm` | state | BOOL | FALSE | latched alarm |
| `HighDischargeAlm` | state | BOOL | FALSE | latched alarm |
| `P201_FailToRun` | state | BOOL | FALSE | latched alarm |
| `P202_FailToRun` | state | BOOL | FALSE | latched alarm |

Field signals keep the names in the I/O drawing's Tag column.
