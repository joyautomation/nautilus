# Functional specification: lift-station

## Plant

| Equipment | Name | Class | Area |
| --- | --- | --- | --- |
| WetWell | Wet well | Tank | Lift station |
| P101 | P-101 | CentrifugalPump | Lift station |
| P102 | P-102 | CentrifugalPump | Lift station |

Flows:

- WetWell to P101 (sewage)
- WetWell to P102 (sewage)

## Requirements

### R1 Duty and standby sequencing

*Kind: sequence. Area: Station.*

The station calls its pumps by wet-well level and shares the duty between them.

#### R1.1 Lead pump

*Kind: sequence. Area: Station.*

When the level reaches `LeadOnLevel` the lead pump starts. When it falls
to `LeadOffLevel` the pump keeps running for `PostRunSec`, then stops.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| LeadOnLevel | setpoint | 60 | % | Lead pump call |
| LeadOffLevel | setpoint | 30 | % | Lead pump drop-out (starts post-run) |
| PostRunSec | setpoint | 20 | s | Pump-down time after LeadOff |
| LeadIsP101 | state | true |  | Duty pointer: true while P-101 is lead |

#### R1.2 Lag pump

*Kind: sequence. Area: Station.*

When the level reaches `LagOnLevel` the standby pump joins the lead. It
drops out again at `LagOffLevel`, while the lead keeps running.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| LagOnLevel | setpoint | 80 | % | Lag pump call |
| LagOffLevel | setpoint | 55 | % | Lag pump drop-out |

#### R1.3 Alternation

*Kind: sequence. Area: Station.*

After each completed cycle the duty passes to the other pump.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| CycleCount | state | 0 |  | Lead-call cycle count |
| LeadIsP101 | state | true |  | Duty pointer: true while P-101 is lead |

#### R1.4 Lead selection

*Kind: sequence. Area: Station.*

`LeadSelect` lets the operator hold P-101 or P-102 as lead, or leave it
to alternate. A held pump keeps the lead across a pump-down.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| LeadSelect | setpoint | 0 |  | Lead pump: 0 alternate each cycle, 1 P-101, 2 P-102 |
| LeadIsP101 | state | true |  | Duty pointer: true while P-101 is lead |

#### R1.5 Never lead with a pump that cannot run

*Kind: sequence. Area: Station. Equipment: P101, P102.*

A pump that is in Off, or whose permissive is false, is not fit to lead.
The sequence gives the lead to the other pump before the call, and fails
over to it if the call came first.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| P101_DutyOk | state | false |  | P-101 fit to be lead: in Auto and available |
| P102_DutyOk | state | false |  | P-102 fit to be lead: in Auto and available |
| LeadIsP101 | state | true |  | Duty pointer: true while P-101 is lead |

### R2 Failover and lockout

*Kind: sequence. Area: Station.*

A pump that does not run when called is replaced, and a pump that keeps failing is locked out.

#### R2.1 Fail-to-run failover

*Kind: sequence. Area: Station. Equipment: P101, P102.*

A pump called to run that does not confirm it is running within its fail-to-run delay
raises its fail-to-run alarm, and the standby pump takes the call.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| P101_FailToRun | state | false |  | P-101 commanded but never confirmed running |
| P102_FailToRun | state | false |  | P-102 commanded but never confirmed running |
| ResetFaults | setpoint | false |  | Pulse: clear fail-to-run latches |

| Alarm | Name | Priority | On delay |
| --- | --- | --- | --- |
| P101_FailToRun | P-101 failed to run | high |  |
| P102_FailToRun | P-102 failed to run | high |  |

#### R2.2 Lockout after three trips

*Kind: sequence. Area: Station. Equipment: P101, P102.*

The third fail-to-run trip locks the pump out, so it is not available.
Only a reset clears the lockout and the trip count.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| P101_LockedOut | state | false |  | P-101 locked out after three fail-to-run trips |
| P102_LockedOut | state | false |  | P-102 locked out after three fail-to-run trips |
| P101_Avail | state | false |  | P-101 available (not failed, not locked out, permissive, not Off) |
| P102_Avail | state | false |  | P-102 available (not failed, not locked out, permissive, not Off) |
| ResetFaults | setpoint | false |  | Pulse: clear fail-to-run latches |

| Alarm | Name | Priority | On delay |
| --- | --- | --- | --- |
| P101_LockedOut | P-101 locked out (3 fail-to-run trips) | high |  |
| P102_LockedOut | P-102 locked out (3 fail-to-run trips) | high |  |

### R3 Interlocks and overrides

*Kind: interlock. Area: Station.*

Wet-well floats and pump faults override or block the sequence.

#### R3.1 High-high float

*Kind: interlock. Area: Station. Equipment: WetWell, P101, P102.*

The high-high float runs both pumps whatever the sequence says, unless
a pump's selector is Off, and raises a critical alarm.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| LSHH101 | state | false |  | High-high float (LSHH-101) |
| P101_Mode | setpoint | 2 |  | P-101 HOA: 0 Off, 1 Hand, 2 Auto |
| P102_Mode | setpoint | 2 |  | P-102 HOA: 0 Off, 1 Hand, 2 Auto |

| Alarm | Name | Priority | On delay |
| --- | --- | --- | --- |
| LSHH101 | Wet-well high-high (LSHH-101) | critical | 2s |

#### R3.2 Permissive

*Kind: interlock. Area: Station. Equipment: P101, P102, WetWell.*

A pump's permissive is false, and it does not start, while its seal-leak
probe or VFD fault is active, or while the low-low float shows a dry
well. The low-low float blocks both pumps.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| P101_Permissive | state | false |  | P-101 permissive to run |
| P102_Permissive | state | false |  | P-102 permissive to run |
| LSLL101 | state | false |  | Low-low float (LSLL-101) |
| P101_SealFail | state | false |  | P-101 seal-leak probe |
| P101_VfdFault | state | false |  | P-101 VFD fault |

| Alarm | Name | Priority | On delay |
| --- | --- | --- | --- |
| P101_VfdFault | P-101 VFD fault | high | 1s |
| P101_SealFail | P-101 seal-leak probe | medium | 5s |

#### R3.3 Dry-run hold

*Kind: interlock. Area: Station. Equipment: WetWell, P101, P102.*

A pump in Hand that pumps the well down to the low-low float is stopped
and both pumps are held off until the level has refilled to
`LeadOffLevel`, so the pump does not chatter on the float's reset.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| DryRunHold | state | false |  | Dry-run protection: low-low tripped, pumps held off until the well refills to Lead off |
| LSLL101 | state | false |  | Low-low float (LSLL-101) |
| LeadOffLevel | setpoint | 30 | % | Lead pump drop-out (starts post-run) |

### R4 Modes

*Kind: mode. Area: Station.*

Each pump's selector decides how it is run.

#### R4.1 Hand

*Kind: mode. Area: Station. Equipment: P101, P102.*

A pump in Hand runs at its own `HandSpeedHz`, whatever the level.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| P101_Mode | setpoint | 2 |  | P-101 HOA: 0 Off, 1 Hand, 2 Auto |
| P102_Mode | setpoint | 2 |  | P-102 HOA: 0 Off, 1 Hand, 2 Auto |
| P101_HandSpeedHz | setpoint | 45 | Hz | P-101 speed commanded in Hand |
| P102_HandSpeedHz | setpoint | 45 | Hz | P-102 speed commanded in Hand |

### R5 Level control

*Kind: control. Area: Station.*

The pumps' speed follows the wet-well level.

#### R5.1 Level loop

*Kind: control. Area: Station. Equipment: WetWell.*

One PID on wet-well level, setpoint `LevelSP`, sets the speed reference.
Above the setpoint the speed rises. Below it, the speed backs down to
`MinSpeedHz`.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| LevelSP | setpoint | 45 | % | Level PID setpoint (pump speed loop) |
| SpeedRef | state | 0 | Hz | Level PID output |
| MinSpeedHz | setpoint | 30 | Hz | Speed command floor |
| MaxSpeedHz | setpoint | 60 | Hz | Speed command ceiling |

#### R5.2 Storm inflow

*Kind: control. Area: Station. Equipment: WetWell.*

Under a storm inflow the level stays below the high-level alarm, and when
the storm passes the pumps settle and stop.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| LIT101_Level | state | 0 | % | Wet-well level (LIT-101) |
| InflowGpm | setpoint | 190 | gpm | Bench only: base inflow (a storm is 950) |

### R6 Alarms

*Kind: alarm. Area: Station.*

Wet-well level alarms.

#### R6.1 High level

*Kind: alarm. Area: Station. Equipment: WetWell.*

The high-level alarm latches when the level reaches `HighLevelAlmSP` and
clears only at 5 points below it.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| HighLevelAlmSP | setpoint | 90 | % | High level alarm setpoint (LIT-101) |
| HighLevelAlm | state | false |  | High level alarm (LIT-101, latched with hysteresis) |

| Alarm | Name | Priority | On delay |
| --- | --- | --- | --- |
| HighLevel | Wet-well high level (LIT-101) | high | 10s |

#### R6.2 Shelving

*Kind: alarm. Area: Station.*

A shelved alarm is silent while shelved, and always comes back when the shelf expires.

| Alarm | Name | Priority | On delay |
| --- | --- | --- | --- |
| HighLevel | Wet-well high level (LIT-101) | high | 10s |

### R7 Statistics

*Area: Station.*

The station keeps running totals.

#### R7.1 Runtime, starts and flow

*Area: Station. Equipment: P101, P102.*

Each pump accumulates its run hours and its start count, and the station totalizes discharge flow.

| Tag | Role | Initial value | Unit | Description |
| --- | --- | --- | --- | --- |
| P101_Stats | state | map[Hours:0 LastRunSec:0 Starts:0] |  | P-101 runtime stats |
| P102_Stats | state | map[Hours:0 LastRunSec:0 Starts:0] |  | P-102 runtime stats |
| StationFlowGal | state | 0 | gal | Totalized discharge volume, today |

## Alarms

| Alarm | Name | Tag | Priority | Class | Equipment | On delay |
| --- | --- | --- | --- | --- | --- | --- |
| BothUnavail | Both pumps unavailable | BothUnavail | critical | equipment | WetWell | 5s |
| HighLevel | Wet-well high level (LIT-101) | HighLevelAlm | high | process | WetWell | 10s |
| LSHH101 | Wet-well high-high (LSHH-101) | LSHH101 | critical | process | WetWell | 2s |
| LSLL101 | Wet-well low-low (LSLL-101) | LSLL101 | medium | process | WetWell | 5s |
| P101_FailToRun | P-101 failed to run | P101_FailToRun | high | equipment | P101 |  |
| P101_LockedOut | P-101 locked out (3 fail-to-run trips) | P101_LockedOut | high | equipment | P101 |  |
| P101_OverTemp | P-101 motor over-temperature | P101_OverTemp | high | equipment | P101 | 2s |
| P101_SealFail | P-101 seal-leak probe | P101_SealFail | medium | equipment | P101 | 5s |
| P101_VfdFault | P-101 VFD fault | P101_VfdFault | high | equipment | P101 | 1s |
| P102_FailToRun | P-102 failed to run | P102_FailToRun | high | equipment | P102 |  |
| P102_LockedOut | P-102 locked out (3 fail-to-run trips) | P102_LockedOut | high | equipment | P102 |  |
| P102_OverTemp | P-102 motor over-temperature | P102_OverTemp | high | equipment | P102 | 2s |
| P102_SealFail | P-102 seal-leak probe | P102_SealFail | medium | equipment | P102 | 5s |
| P102_VfdFault | P-102 VFD fault | P102_VfdFault | high | equipment | P102 | 1s |
