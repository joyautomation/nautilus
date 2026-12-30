(* naut equipment template: Pump. A copy that is now the project's own:
   change what your pumps need. *)

TYPE
  Pump : STRUCT
    Auto      : BOOL; (* TRUE: AutoRun decides; FALSE: Start and Stop *)
    AutoRun   : BOOL; (* what your logic asks for in auto *)
    Start     : BOOL; (* operator buttons *)
    Stop      : BOOL;
    Reset     : BOOL; (* clears a fail-to-run *)
    RunCmd    : BOOL; (* to the starter *)
    Running   : BOOL; (* run feedback from the field *)
    Amps      : REAL; (* motor current from the field *)
    SpeedPct  : REAL; (* what the symbol spins at; a drive's speed replaces it *)
    Tripped   : BOOL; (* overload or protection trip from the field *)
    FailToRun : BOOL; (* told to run and did not, within 5 s *)
    Fault     : BOOL; (* tripped, or failed to run *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK PumpControl
(* Hand or auto, start and stop and fail to run (lib/EquipmentStartStop.st). *)
VAR_IN_OUT
    p : Pump;
END_VAR
VAR
    run : EquipmentStartStop;
END_VAR

run(Auto := p.Auto, AutoRun := p.AutoRun, Start := p.Start, Stop := p.Stop,
    Reset := p.Reset, Tripped := p.Tripped, Running := p.Running,
    RunWas := p.RunCmd, FailWas := p.FailToRun, FailTime := T#5s);
p.FailToRun := run.FailToRun;
p.Fault := run.Fault;
p.RunCmd := run.Run;
IF p.Running THEN
    p.SpeedPct := 100.0;
ELSE
    p.SpeedPct := 0.0;
END_IF;
END_FUNCTION_BLOCK
