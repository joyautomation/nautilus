(* naut equipment template: the start and stop logic that pumps and motors
   share. A copy that is now the project's own; a change here changes every
   equipment that uses it. *)

FUNCTION_BLOCK EquipmentStartStop
(* Hand or auto, start and stop, and fail to run. A fault drops the run
   request: in hand the operator presses Start again after it clears.
   Start and Reset act on the press, not while held. The equipment's tag
   holds the outputs, and hands the two it latches (RunCmd, FailToRun) back
   in as they stand. *)
VAR_INPUT
    Auto     : BOOL; (* TRUE: AutoRun decides; FALSE: Start and Stop *)
    AutoRun  : BOOL;
    Start    : BOOL;
    Stop     : BOOL;
    Reset    : BOOL; (* clears a fail-to-run *)
    Tripped  : BOOL;
    Running  : BOOL; (* run feedback *)
    RunWas   : BOOL; (* RunCmd as it stands *)
    FailWas  : BOOL; (* FailToRun as it stands *)
    FailTime : TIME; (* how long it may take to report running; T#0s: T#5s *)
END_VAR
VAR_OUTPUT
    Run       : BOOL;
    FailToRun : BOOL;
    Fault     : BOOL; (* tripped, or failed to run *)
END_VAR
VAR
    request : BOOL;
    started : R_TRIG; (* a held button acts once *)
    cleared : R_TRIG;
    noRun   : TON;
    wait    : TIME;
END_VAR

started(CLK := Start);
cleared(CLK := Reset);
IF Auto THEN
    request := AutoRun;
ELSIF Stop THEN
    request := FALSE;
ELSIF started.Q THEN
    request := TRUE;
END_IF;

FailToRun := FailWas;
IF cleared.Q AND NOT Tripped THEN
    FailToRun := FALSE;
END_IF;
IF FailTime > T#0s THEN
    wait := FailTime;
ELSE
    wait := T#5s;
END_IF;
noRun(IN := RunWas AND NOT Running, PT := wait);
IF noRun.Q THEN
    FailToRun := TRUE;
END_IF;
Fault := Tripped OR FailToRun;
IF Fault THEN
    request := FALSE;
END_IF;
Run := request;
END_FUNCTION_BLOCK
