(* naut equipment template: Motor. A copy that is now the project's own:
   change what your motors need. A motor on a variable-speed drive. *)

TYPE
  Motor : STRUCT
    Auto        : BOOL; (* TRUE: AutoRun decides; FALSE: Start and Stop *)
    AutoRun     : BOOL; (* what your logic asks for in auto *)
    Start       : BOOL; (* operator buttons *)
    Stop        : BOOL;
    Reset       : BOOL; (* clears a fail-to-run *)
    SpeedSpPct  : REAL := 100.0; (* speed asked for, 0 to 100: the operator's,
                  or your logic's in auto *)
    StartTime   : TIME := T#5s; (* how long it may take to report running:
                  a soft start or a long ramp takes more. Set it for one motor
                  with init: on its tag, with a unit (T#30s); T#0s means T#5s *)
    RunCmd      : BOOL; (* to the drive *)
    SpeedCmdPct : REAL; (* speed reference to the drive; 0 while stopped *)
    Running     : BOOL; (* run feedback from the drive *)
    SpeedPct    : REAL; (* speed feedback from the drive; with none, copy
                  SpeedCmdPct here *)
    Amps        : REAL; (* motor current from the drive *)
    Tripped     : BOOL; (* drive fault or overload from the field *)
    FailToRun   : BOOL; (* told to run and did not, within StartTime *)
    Fault       : BOOL; (* tripped, or failed to run *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK MotorControl
(* Hand or auto, start and stop and fail to run (lib/EquipmentStartStop.st), and the
   speed reference. *)
VAR_IN_OUT
    m : Motor;
END_VAR
VAR
    run : EquipmentStartStop;
END_VAR

run(Auto := m.Auto, AutoRun := m.AutoRun, Start := m.Start, Stop := m.Stop,
    Reset := m.Reset, Tripped := m.Tripped, Running := m.Running,
    RunWas := m.RunCmd, FailWas := m.FailToRun, FailTime := m.StartTime);
m.FailToRun := run.FailToRun;
m.Fault := run.Fault;
m.RunCmd := run.Run;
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
