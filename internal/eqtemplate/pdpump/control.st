(* naut equipment template: PDPump. A copy that is now the project's own:
   change what your pumps need. A positive displacement pump (rotary lobe,
   progressive cavity, gear) on a variable-speed drive. Fit a relief valve:
   against a shut valve the pressure trip here is not the protection. General
   engineering practice, not taken from a datasheet: check it against your
   pump's. *)

TYPE
  PDPump : STRUCT
    Auto          : BOOL; (* TRUE: AutoRun decides; FALSE: Start and Stop *)
    AutoRun       : BOOL; (* what your logic asks for in auto *)
    Start         : BOOL; (* operator buttons *)
    Stop          : BOOL;
    Reset         : BOOL; (* clears a fail-to-run and the two trips; a
                    high-pressure trip only once Pressure is back down *)
    SpeedSpPct    : REAL := 100.0; (* speed asked for, 0 to 100 *)
    MinSpeedPct   : REAL;          (* the drive is run no slower than this *)
    MaxSpeedPct   : REAL := 100.0; (* and no faster than this *)
    StartTime     : TIME := T#5s; (* how long it may take to report running;
                    T#0s means T#5s *)
    MaxPressure   : REAL; (* high-pressure trip above this, in Pressure's
                    unit. 0: off *)
    PressTripTime : TIME := T#500ms; (* how long above it; T#0s means
                    T#500ms *)
    MinFlow       : REAL; (* low-flow trip below this, in Flow's unit. 0: off,
                    and there is no dry-run protection *)
    LowFlowTime   : TIME := T#10s; (* how long Flow may stay below MinFlow
                    while running; T#0s means T#10s *)
    RunCmd        : BOOL; (* to the drive *)
    SpeedCmdPct   : REAL; (* speed reference to the drive; 0 while stopped *)
    Running       : BOOL; (* run feedback from the drive *)
    SpeedPct      : REAL; (* speed feedback from the drive; with none, copy
                    SpeedCmdPct here *)
    Amps          : REAL; (* motor current from the drive *)
    Pressure      : REAL; (* discharge pressure transmitter *)
    Flow          : REAL; (* from a discharge flow meter, where fitted *)
    Tripped       : BOOL; (* drive fault or overload from the field *)
    HighPressTrip : BOOL; (* held until Reset with the pressure down *)
    LowFlowTrip   : BOOL; (* held until Reset *)
    Held          : BOOL; (* auto is held off after a fault: drop AutoRun, or
                    select hand *)
    FailToRun     : BOOL; (* told to run and did not, within StartTime *)
    Fault         : BOOL; (* tripped, or failed to run *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK PDPumpControl
(* Hand or auto, start and stop and fail to run (lib/EquipmentStartStop.st), the
   speed reference, and the high-pressure and low-flow trips. After any fault
   nothing starts by itself: in auto, AutoRun has to drop first. *)
VAR_IN_OUT
    p : PDPump;
END_VAR
VAR
    run     : EquipmentStartStop;
    cleared : R_TRIG;
    tooHigh : TON;
    noFlow  : TON;
    wait    : TIME;
    lowest  : REAL;
    highest : REAL;
END_VAR

cleared(CLK := p.Reset);
IF cleared.Q THEN
    p.LowFlowTrip := FALSE;
    IF p.MaxPressure <= 0.0 OR p.Pressure <= p.MaxPressure THEN
        p.HighPressTrip := FALSE;
    END_IF;
END_IF;

(* the pressure is watched as soon as the pump is told to run, feedback or not;
   a stopped pump may hold its line's pressure *)
IF p.PressTripTime > T#0s THEN
    wait := p.PressTripTime;
ELSE
    wait := T#500ms;
END_IF;
tooHigh(IN := (p.RunCmd OR p.Running) AND p.MaxPressure > 0.0 AND p.Pressure > p.MaxPressure, PT := wait);
IF tooHigh.Q THEN
    p.HighPressTrip := TRUE;
END_IF;
(* the low-flow watch ends with the run command, so a long ramp down does not
   trip it *)
IF p.LowFlowTime > T#0s THEN
    wait := p.LowFlowTime;
ELSE
    wait := T#10s;
END_IF;
noFlow(IN := p.RunCmd AND p.Running AND p.MinFlow > 0.0 AND p.Flow < p.MinFlow, PT := wait);
IF noFlow.Q THEN
    p.LowFlowTrip := TRUE;
END_IF;

run(Auto := p.Auto, AutoRun := p.AutoRun AND NOT p.Held, Start := p.Start,
    Stop := p.Stop, Reset := p.Reset,
    Tripped := p.Tripped OR p.HighPressTrip OR p.LowFlowTrip,
    Running := p.Running, RunWas := p.RunCmd, FailWas := p.FailToRun,
    FailTime := p.StartTime);
p.FailToRun := run.FailToRun;
p.Fault := run.Fault;
p.RunCmd := run.Run;

IF p.Fault THEN
    p.Held := TRUE;
END_IF;
IF NOT p.Auto OR NOT p.AutoRun THEN
    p.Held := FALSE;
END_IF;

IF p.RunCmd THEN
    highest := p.MaxSpeedPct;
    IF highest > 100.0 THEN
        highest := 100.0;
    ELSIF highest < 0.0 THEN
        highest := 0.0;
    END_IF;
    lowest := p.MinSpeedPct;
    IF lowest < 0.0 THEN
        lowest := 0.0;
    END_IF;
    IF lowest > highest THEN
        lowest := highest;
    END_IF;
    p.SpeedCmdPct := p.SpeedSpPct;
    (* written this way round so that a setpoint that is not a number gives
       the lowest speed *)
    IF NOT (p.SpeedCmdPct >= lowest) THEN
        p.SpeedCmdPct := lowest;
    ELSIF p.SpeedCmdPct > highest THEN
        p.SpeedCmdPct := highest;
    END_IF;
ELSE
    p.SpeedCmdPct := 0.0;
END_IF;
END_FUNCTION_BLOCK
