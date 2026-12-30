(* naut equipment template: Conveyor. A copy that is now the project's own:
   change what your conveyors need. A belt conveyor with a zero-speed switch,
   a pull cord and a belt alignment switch. *)

TYPE
  Conveyor : STRUCT
    Auto      : BOOL; (* TRUE: AutoRun decides; FALSE: Start and Stop *)
    AutoRun   : BOOL; (* what your logic asks for in auto *)
    Start     : BOOL; (* operator buttons *)
    Stop      : BOOL;
    Reset     : BOOL; (* clears a trip once its cause is gone *)
    StartTime : TIME := T#5s; (* how long the belt may take to move, at a
                  start or after a stall. Set it for one conveyor with init:
                  on its tag, with a unit (T#30s); T#0s means T#5s *)
    RunCmd    : BOOL; (* to the motor starter *)
    Moving    : BOOL; (* from the zero-speed switch: the belt is moving *)
    CordOk    : BOOL := TRUE; (* from the pull cord switches: FALSE when a
                  cord is pulled *)
    AlignOk   : BOOL := TRUE; (* from the belt alignment switches: FALSE when
                  the belt has wandered *)
    CordTrip  : BOOL; (* a cord was pulled and has not been reset *)
    AlignTrip : BOOL; (* the belt wandered and has not been reset *)
    FailToRun : BOOL; (* told to run and did not move, within StartTime *)
    Fault     : BOOL; (* tripped, or failed to run *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK ConveyorControl
(* Hand or auto, start and stop, fail to run, and the pull cord and alignment
   trips. A trip stays until Reset is pressed with the switch healthy again,
   so the belt does not start by itself when the cord is pulled back. This is
   not the safety function: wire the pull cord into the starter's control
   circuit as well. A fault drops the run request: in hand the operator
   presses Start again. Start and Reset act on the press, not while held. *)
VAR_IN_OUT
    c : Conveyor;
END_VAR
VAR
    request : BOOL;
    start   : R_TRIG; (* a held button acts once *)
    reset   : R_TRIG;
    noMove  : TON;
    startIn : TIME; (* StartTime, or T#5s where it is not set *)
END_VAR

start(CLK := c.Start);
reset(CLK := c.Reset);
IF c.Auto THEN
    request := c.AutoRun;
ELSIF c.Stop THEN
    request := FALSE;
ELSIF start.Q THEN
    request := TRUE;
END_IF;

IF reset.Q THEN
    c.FailToRun := FALSE;
    c.CordTrip := FALSE;
    c.AlignTrip := FALSE;
END_IF;
(* after Reset, so a switch still unhealthy trips again at once *)
IF NOT c.CordOk THEN
    c.CordTrip := TRUE;
END_IF;
IF NOT c.AlignOk THEN
    c.AlignTrip := TRUE;
END_IF;
IF c.StartTime > T#0s THEN
    startIn := c.StartTime;
ELSE
    startIn := T#5s;
END_IF;
noMove(IN := c.RunCmd AND NOT c.Moving, PT := startIn);
IF noMove.Q THEN
    c.FailToRun := TRUE;
END_IF;
c.Fault := c.CordTrip OR c.AlignTrip OR c.FailToRun;
IF c.Fault THEN
    request := FALSE;
END_IF;
c.RunCmd := request;
END_FUNCTION_BLOCK
