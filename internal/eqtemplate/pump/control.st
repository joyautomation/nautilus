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
(* Hand or auto, start and stop, and fail to run. A fault drops the run
   request: in hand the operator presses Start again after it clears.
   Start and Reset act on the press, not while held. *)
VAR_IN_OUT
    p : Pump;
END_VAR
VAR
    request : BOOL;
    start   : R_TRIG; (* a held button acts once *)
    reset   : R_TRIG;
    noRun   : TON;
END_VAR

start(CLK := p.Start);
reset(CLK := p.Reset);
IF p.Auto THEN
    request := p.AutoRun;
ELSIF p.Stop THEN
    request := FALSE;
ELSIF start.Q THEN
    request := TRUE;
END_IF;

IF reset.Q AND NOT p.Tripped THEN
    p.FailToRun := FALSE;
END_IF;
noRun(IN := p.RunCmd AND NOT p.Running, PT := T#5s);
IF noRun.Q THEN
    p.FailToRun := TRUE;
END_IF;
p.Fault := p.Tripped OR p.FailToRun;
IF p.Fault THEN
    request := FALSE;
END_IF;
p.RunCmd := request;
IF p.Running THEN
    p.SpeedPct := 100.0;
ELSE
    p.SpeedPct := 0.0;
END_IF;
END_FUNCTION_BLOCK
