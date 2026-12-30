(* naut equipment template: Motor. A copy that is now the project's own:
   change what your motors need. A motor on a variable-speed drive. One on a
   plain contactor has no speed: take SpeedSpPct, SpeedCmdPct and SpeedPct out
   of this file, lib/MotorSim.st, the asset type (bind, reading, setpoint,
   trend) and the test. *)

TYPE
  Motor : STRUCT
    Auto        : BOOL; (* TRUE: AutoRun decides; FALSE: Start and Stop *)
    AutoRun     : BOOL; (* what your logic asks for in auto *)
    Start       : BOOL; (* operator buttons *)
    Stop        : BOOL;
    Reset       : BOOL; (* clears a fail-to-run *)
    SpeedSpPct  : REAL := 100.0; (* speed asked for, 0 to 100: the operator's,
                  or your logic's in auto *)
    StartSec    : DINT := 5; (* seconds it may take to report running: a soft
                  start or a long ramp takes more. Set it for one motor with
                  init: on its tag; 0 means 5 *)
    RunCmd      : BOOL; (* to the drive *)
    SpeedCmdPct : REAL; (* speed reference to the drive; 0 while stopped *)
    Running     : BOOL; (* run feedback from the drive *)
    SpeedPct    : REAL; (* speed feedback from the drive; with none, copy
                  SpeedCmdPct here *)
    Amps        : REAL; (* motor current from the drive *)
    Tripped     : BOOL; (* drive fault or overload from the field *)
    FailToRun   : BOOL; (* told to run and did not, within StartSec *)
    Fault       : BOOL; (* tripped, or failed to run *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK MotorControl
(* Hand or auto, start and stop, speed reference, and fail to run. A fault
   drops the run request: in hand the operator presses Start again after it
   clears. Start and Reset act on the press, not while held. *)
VAR_IN_OUT
    m : Motor;
END_VAR
VAR
    request : BOOL;
    start   : R_TRIG; (* a held button acts once *)
    reset   : R_TRIG;
    noRun   : TON;
    startIn : TIME; (* StartSec as a TIME *)
END_VAR

start(CLK := m.Start);
reset(CLK := m.Reset);
IF m.Auto THEN
    request := m.AutoRun;
ELSIF m.Stop THEN
    request := FALSE;
ELSIF start.Q THEN
    request := TRUE;
END_IF;

IF reset.Q AND NOT m.Tripped THEN
    m.FailToRun := FALSE;
END_IF;
IF m.StartSec > 0 THEN
    startIn := DINT_TO_TIME(m.StartSec * 1000);
ELSE
    startIn := T#5s;
END_IF;
noRun(IN := m.RunCmd AND NOT m.Running, PT := startIn);
IF noRun.Q THEN
    m.FailToRun := TRUE;
END_IF;
m.Fault := m.Tripped OR m.FailToRun;
IF m.Fault THEN
    request := FALSE;
END_IF;
m.RunCmd := request;
IF m.RunCmd THEN
    m.SpeedCmdPct := m.SpeedSpPct;
ELSE
    m.SpeedCmdPct := 0.0;
END_IF;
IF m.SpeedCmdPct > 100.0 THEN
    m.SpeedCmdPct := 100.0;
ELSIF m.SpeedCmdPct < 0.0 THEN
    m.SpeedCmdPct := 0.0;
END_IF;
END_FUNCTION_BLOCK
