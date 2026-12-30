(* naut equipment template: VFDPump. A copy that is now the project's own:
   change what your pumps need. A centrifugal pump on a variable-speed drive.
   General engineering practice, not taken from a datasheet: check it against
   your pump's. *)

TYPE
  VFDPump : STRUCT
    Auto          : BOOL; (* TRUE: AutoRun decides; FALSE: Start and Stop *)
    AutoRun       : BOOL; (* what your logic asks for in auto *)
    Start         : BOOL; (* operator buttons *)
    Stop          : BOOL;
    Reset         : BOOL; (* clears a fail-to-run and the two trips *)
    SpeedSpPct    : REAL := 100.0; (* speed asked for, 0 to 100: the
                    operator's, or your logic's *)
    MinSpeedPct   : REAL := 30.0; (* the drive is not run slower than this *)
    StartTime     : TIME := T#5s; (* how long it may take to report running;
                    T#0s means T#5s *)
    MinFlow       : REAL; (* low-flow trip below this, in Flow's unit. 0: off,
                    and there is no dry-run protection *)
    LowFlowTime   : TIME := T#10s; (* how long Flow may stay below MinFlow
                    while running; T#0s means T#10s *)
    MaxPressure   : REAL; (* high-pressure trip above this, in Pressure's
                    unit. 0: off *)
    RunCmd        : BOOL; (* to the drive *)
    SpeedCmdPct   : REAL; (* speed reference to the drive; 0 while stopped *)
    Running       : BOOL; (* run feedback from the drive *)
    SpeedPct      : REAL; (* speed feedback from the drive; with none, copy
                    SpeedCmdPct here *)
    Amps          : REAL; (* motor current from the drive *)
    Flow          : REAL; (* from a discharge flow meter, where fitted *)
    Pressure      : REAL; (* from a discharge pressure transmitter, where
                    fitted *)
    Tripped       : BOOL; (* drive fault or overload from the field *)
    LowFlowTrip   : BOOL; (* held until Reset *)
    HighPressTrip : BOOL; (* held until Reset *)
    FailToRun     : BOOL; (* told to run and did not, within StartTime *)
    Fault         : BOOL; (* tripped, or failed to run *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK VFDPumpControl
(* Hand or auto, start and stop and fail to run (lib/EquipmentStartStop.st), the
   speed reference, and the low-flow and high-pressure trips. *)
VAR_IN_OUT
    p : VFDPump;
END_VAR
VAR
    run     : EquipmentStartStop;
    cleared : R_TRIG;
    noFlow  : TON;
    tooHigh : TON;
    wait    : TIME;
END_VAR

cleared(CLK := p.Reset);
IF cleared.Q THEN
    p.LowFlowTrip := FALSE;
    p.HighPressTrip := FALSE;
END_IF;

(* both watch only a pump that is running: a stopped one has no flow, and the
   line may hold its pressure. The low-flow watch also ends with the run
   command, so a long ramp down does not trip it *)
IF p.LowFlowTime > T#0s THEN
    wait := p.LowFlowTime;
ELSE
    wait := T#10s;
END_IF;
noFlow(IN := p.RunCmd AND p.Running AND p.MinFlow > 0.0 AND p.Flow < p.MinFlow, PT := wait);
IF noFlow.Q THEN
    p.LowFlowTrip := TRUE;
END_IF;
tooHigh(IN := p.Running AND p.MaxPressure > 0.0 AND p.Pressure > p.MaxPressure, PT := T#2s);
IF tooHigh.Q THEN
    p.HighPressTrip := TRUE;
END_IF;

run(Auto := p.Auto, AutoRun := p.AutoRun, Start := p.Start, Stop := p.Stop,
    Reset := p.Reset, Tripped := p.Tripped OR p.LowFlowTrip OR p.HighPressTrip,
    Running := p.Running, RunWas := p.RunCmd, FailWas := p.FailToRun,
    FailTime := p.StartTime);
p.FailToRun := run.FailToRun;
p.Fault := run.Fault;
p.RunCmd := run.Run;

IF p.RunCmd THEN
    p.SpeedCmdPct := p.SpeedSpPct;
    IF p.SpeedCmdPct < p.MinSpeedPct THEN
        p.SpeedCmdPct := p.MinSpeedPct;
    END_IF;
    IF p.SpeedCmdPct > 100.0 THEN
        p.SpeedCmdPct := 100.0;
    ELSIF p.SpeedCmdPct < 0.0 THEN
        p.SpeedCmdPct := 0.0;
    END_IF;
ELSE
    p.SpeedCmdPct := 0.0;
END_IF;
END_FUNCTION_BLOCK
