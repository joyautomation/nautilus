# FAT procedure: lift-station

In the test steps, the Do column sets inputs by simulation or by force on the test bench.

## Requirements

### Trace

| Requirement | Title | Verified by | Tests |
| --- | --- | --- | --- |
| R1.1 | Lead pump | test | 1 |
| R1.2 | Lag pump | test | 1 |
| R1.3 | Alternation | test | 2 |
| R1.4 | Lead selection | test | 1 |
| R1.5 | Never lead with a pump that cannot run | test | 3 |
| R2.1 | Fail-to-run failover | test | 1 |
| R2.2 | Lockout after three trips | test | 1 |
| R3.1 | High-high float | test | 1 |
| R3.2 | Permissive | test | 3 |
| R3.3 | Dry-run hold | test | 1 |
| R4.1 | Hand | test | 1 |
| R5.1 | Level loop | test | 1 |
| R5.2 | Storm inflow | test | 1 |
| R6.1 | High level | test | 1 |
| R6.2 | Shelving | test | 1 |
| R7.1 | Runtime, starts and flow | test | 1 |

### R1 Duty and standby sequencing

#### R1.1 Lead pump

When the level reaches `LeadOnLevel` the lead pump starts. When it falls
to `LeadOffLevel` the pump keeps running for `PostRunSec`, then stops.

Test: R1.1 lead pump starts at LeadOn and post-runs after LeadOff

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set P101_Running to true |  |  |  |  |
| 2 | wait 1s | LeadIsP101 is true; P101_RunCmd is true |  |  |  |
| 3 | set LIT101_Level to 25; wait 1s | P101_RunCmd is true |  |  |  |
| 4 | wait 21s | LeadIsP101 is false; P101_RunCmd is false |  |  |  |

#### R1.2 Lag pump

When the level reaches `LagOnLevel` the standby pump joins the lead. It
drops out again at `LagOffLevel`, while the lead keeps running.

Test: R1.2 lag joins at LagOn and drops at LagOff

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set P101_Running to true; set P102_Running to true |  |  |  |  |
| 2 | wait 1s | P101_RunCmd is true; P102_RunCmd is false |  |  |  |
| 3 | set LIT101_Level to 85; wait 1s | P101_RunCmd is true; P102_RunCmd is true |  |  |  |
| 4 | set LIT101_Level to 50; wait 1s | P101_RunCmd is true; P102_RunCmd is false |  |  |  |

#### R1.3 Alternation

After each completed cycle the duty passes to the other pump.

Test: R1.3 duty alternates every completed cycle

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set P101_Running to true; wait 1s | LeadIsP101 is true; P101_RunCmd is true; P102_RunCmd is false |  |  |  |
| 2 | set LIT101_Level to 25; wait 22s | CycleCount is 1; LeadIsP101 is false |  |  |  |
| 3 | set LIT101_Level to 65; set P102_Running to true; wait 1s | CycleCount is 2; P101_RunCmd is false; P102_RunCmd is true |  |  |  |

Test: R1.3 LeadSelect alternate swaps the lead after each pump-down

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set LeadIsP101 to true; set LeadSelect to 0; set P101_Running to true |  |  |  |  |
| 2 | wait 1s | P101_RunCmd is true |  |  |  |
| 3 | set LIT101_Level to 25; wait 23s | LeadIsP101 is false |  |  |  |

#### R1.4 Lead selection

`LeadSelect` lets the operator hold P-101 or P-102 as lead, or leave it
to alternate. A held pump keeps the lead across a pump-down.

Test: R1.4 LeadSelect holds P-102 as lead across a pump-down

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set LeadSelect to 2; set P102_Running to true |  |  |  |  |
| 2 | wait 1s | LeadIsP101 is false; P101_RunCmd is false; P102_RunCmd is true |  |  |  |
| 3 | set LIT101_Level to 25; wait 22s | P102_RunCmd is false |  |  |  |
| 4 | wait 1s | LeadIsP101 is false |  |  |  |

#### R1.5 Never lead with a pump that cannot run

A pump that is in Off, or whose permissive is false, is not fit to lead.
The sequence gives the lead to the other pump before the call, and fails
over to it if the call came first.

Test: R1.5 R3.2 a seal fail on the lead hands the call to the standby at once

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set P101_SealFail to true; set P102_Running to true; wait 1s | LeadIsP101 is false; P101_Permissive is false; P101_RunCmd is false; P102_RunCmd is true |  |  |  |

Test: R1.5 a lead in Off hands the lead over while idle, whatever LeadSelect says

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 40; set LeadSelect to 1; set P101_Mode to 0 |  |  |  |  |
| 2 | wait 1s | LeadIsP101 is false |  |  |  |
| 3 | set LIT101_Level to 65; set P102_Running to true; wait 1s | P101_RunCmd is false; P102_RunCmd is true |  |  |  |
| 4 | set LIT101_Level to 25; set P101_Mode to 2; set P102_Running to false; wait 23s | LeadIsP101 is true |  |  |  |

Test: R1.5 a lead switched to Off mid-cycle fails over to the other pump

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set LeadIsP101 to true; set P101_Running to true |  |  |  |  |
| 2 | wait 1s | LeadIsP101 is true; P101_RunCmd is true |  |  |  |
| 3 | set P101_Mode to 0; set P101_Running to false; set P102_Running to true; wait 1s | LeadIsP101 is false; P101_RunCmd is false; P102_RunCmd is true |  |  |  |

### R2 Failover and lockout

#### R2.1 Fail-to-run failover

A pump called to run that does not confirm it is running within its fail-to-run delay
raises its fail-to-run alarm, and the standby pump takes the call.

Test: R2.1 failover on fail-to-run — the standby takes the call and the fault latches an alarm

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65 |  |  |  |  |
| 2 | wait 5.5s | P101_FailToRun is true; P102_RunCmd is true; alarms {active: [P101_FailToRun]} |  |  |  |
| 3 | set ResetFaults to true; wait 200ms | P101_FailToRun is false |  |  |  |

#### R2.2 Lockout after three trips

The third fail-to-run trip locks the pump out, so it is not available.
Only a reset clears the lockout and the trip count.

Test: R2.2 three fail-to-run trips lock the pump out, and a reset clears it

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set LeadIsP101 to true |  |  |  |  |
| 2 | wait 5.7s | P101_FailToRun is true; P101_LockedOut is false |  |  |  |
| 3 | wait 300ms | alarms {active: [P101_FailToRun]} |  |  |  |
| 4 | set LeadIsP101 to true; set ResetFaults to true; wait 200ms | P101_FailToRun is false; P101_LockedOut is false |  |  |  |
| 5 | set LeadIsP101 to true; set ResetFaults to false; wait 5.7s | P101_FailToRun is true; P101_LockedOut is false |  |  |  |
| 6 | set LeadIsP101 to true; set ResetFaults to true; wait 200ms | P101_FailToRun is false; P101_LockedOut is false |  |  |  |
| 7 | set LeadIsP101 to true; set ResetFaults to false; wait 5.7s | P101_Avail is false; P101_FailToRun is true; P101_LockedOut is true |  |  |  |
| 8 | wait 300ms | alarms {active: [P101_FailToRun, P101_LockedOut]} |  |  |  |
| 9 | set ResetFaults to true; wait 200ms | P101_FailToRun is false; P101_LockedOut is false |  |  |  |

### R3 Interlocks and overrides

#### R3.1 High-high float

The high-high float runs both pumps whatever the sequence says, unless
a pump's selector is Off, and raises a critical alarm.

Test: R3.1 the high-high float runs both pumps unless HOA is Off, and alarms critical

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LSHH101 to true; set P101_Mode to 0; set P102_Running to true |  |  |  |  |
| 2 | wait 2.5s | P101_RunCmd is false; P102_RunCmd is true; alarms {active: [LSHH101]} |  |  |  |
| 3 | acknowledge {by: test, ids: [LSHH101]}; run 1 scans | alarms {state: {LSHH101: ack-active}} |  |  |  |
| 4 | set LSHH101 to false; wait 2.5s | alarms {active: [], state: {LSHH101: normal}} |  |  |  |

#### R3.2 Permissive

A pump's permissive is false, and it does not start, while its seal-leak
probe or VFD fault is active, or while the low-low float shows a dry
well. The low-low float blocks both pumps.

Test: R1.5 R3.2 a seal fail on the lead hands the call to the standby at once

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set P101_SealFail to true; set P102_Running to true; wait 1s | LeadIsP101 is false; P101_Permissive is false; P101_RunCmd is false; P102_RunCmd is true |  |  |  |

Test: R3.2 a low-low float blocks the lead's permissive, same as a seal fail

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set LSLL101 to true |  |  |  |  |
| 2 | wait 1s | P101_Permissive is false; P101_RunCmd is false; P102_Permissive is false |  |  |  |

Test: R3.2 a VFD fault blocks the lead's permissive, same as a seal fail

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 65; set P101_VfdFault to true |  |  |  |  |
| 2 | wait 1s | P101_Permissive is false; P101_RunCmd is false |  |  |  |
| 3 | wait 500ms | alarms {active: [P101_VfdFault]} |  |  |  |

#### R3.3 Dry-run hold

A pump in Hand that pumps the well down to the low-low float is stopped
and both pumps are held off until the level has refilled to
`LeadOffLevel`, so the pump does not chatter on the float's reset.

Test: R3.3 a pump in Hand pumps the well to low-low once, then is held off until it refills

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set InflowGpm to 60; set LIT101_Level to 20; set P101_Mode to 1 |  |  |  |  |
| 2 | wait up to 180s for the expected result | LSLL101 is true |  |  |  |
| 3 | wait 1s | DryRunHold is true; P101_RunCmd is false |  |  |  |
| 4 | wait up to 180s for the expected result | LSLL101 is false |  |  |  |
| 5 | wait 1s | DryRunHold is true; P101_RunCmd is false |  |  |  |
| 6 | wait up to 600s for the expected result | DryRunHold is false |  |  |  |
| 7 | wait 2s | P101_RunCmd is true |  |  |  |

### R4 Modes

#### R4.1 Hand

A pump in Hand runs at its own `HandSpeedHz`, whatever the level.

Test: R4.1 hand mode runs each pump at its own hand speed regardless of level

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 10; set P101_HandSpeedHz to 40; set P101_Mode to 1; set P102_HandSpeedHz to 52; set P102_Mode to 1; wait 1s | [{P101_RunCmd: true}, {P101_SpeedCmd: {near: 40, tol: 0.5}}, {P102_RunCmd: true}, {P102_SpeedCmd: {near: 52, tol: 0.5}}] holds |  |  |  |

### R5 Level control

#### R5.1 Level loop

One PID on wet-well level, setpoint `LevelSP`, sets the speed reference.
Above the setpoint the speed rises. Below it, the speed backs down to
`MinSpeedHz`.

Test: R5.1 the level PID raises speed above setpoint and lowers it below

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LeadReq to true |  |  |  |  |
| 2 | set LIT101_Level to 55; wait 25s | SpeedRef is {gt: 40} |  |  |  |
| 3 | set LIT101_Level to 35; wait 60s | SpeedRef is {near: 30, tol: 2} |  |  |  |

#### R5.2 Storm inflow

Under a storm inflow the level stays below the high-level alarm, and when
the storm passes the pumps settle and stop.

Test: R5.2 closed loop rides out a storm inflow and settles once it passes

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set InflowGpm to 640; set LIT101_Level to 45 |  |  |  |  |
| 2 | wait 300s | CycleCount is {ge: 1}; LIT101_Level is {lt: 90} |  |  |  |
| 3 | set InflowGpm to 30; wait up to 900s for the expected result | P101_RunCmd is false; P102_RunCmd is false |  |  |  |

### R6 Alarms

#### R6.1 High level

The high-level alarm latches when the level reaches `HighLevelAlmSP` and
clears only at 5 points below it.

Test: R6.1 the high-level alarm latches at 90% and clears only at or below 85%

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 60 |  |  |  |  |
| 2 | wait 1s | HighLevelAlm is false |  |  |  |
| 3 | set LIT101_Level to 90; wait 1s | HighLevelAlm is true |  |  |  |
| 4 | set LIT101_Level to 87; wait 1s | HighLevelAlm is true |  |  |  |
| 5 | set LIT101_Level to 85; wait 1s | HighLevelAlm is false |  |  |  |

#### R6.2 Shelving

A shelved alarm is silent while shelved, and always comes back when the shelf expires.

Test: R6.2 a shelved high-level alarm is silent and always expires

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set LIT101_Level to 95 |  |  |  |  |
| 2 | wait 11s | alarms {active: [HighLevel]} |  |  |  |
| 3 | shelve {by: test, for: 15m, id: HighLevel}; run 1 scans | alarms {active: [], shelved: [HighLevel]} |  |  |  |
| 4 | wait 16m | alarms {active: [HighLevel], shelved: []} |  |  |  |

### R7 Statistics

#### R7.1 Runtime, starts and flow

Each pump accumulates its run hours and its start count, and the station totalizes discharge flow.

Test: R7.1 stats.st accumulates runtime, starts, and station flow

| Step | Do | Expected | Result | Initials | Date |
| --- | --- | --- | --- | --- | --- |
| 1 | set FIT101_Flow to 160; set P101_Running to false |  |  |  |  |
| 2 | set P101_Running to true; wait 1s | P101_Stats.Starts is 1 |  |  |  |
| 3 | wait 3600s | [{P101_Stats.Starts: 1}, {P101_Stats.Hours: {near: 1, tol: 0.05}}, {StationFlowGal: {near: 9600, tol: 500}}] holds |  |  |  |

## I/O checkout

None in this project.

## Sign-off

| Role | Name | Signature | Date |
| --- | --- | --- | --- |
| Tested by |  |  |  |
| Witnessed by |  |  |  |
| Accepted by |  |  |  |
