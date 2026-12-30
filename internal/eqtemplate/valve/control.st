(* naut equipment template: Valve. A copy that is now the project's own:
   change what your valves need. An on/off valve with a limit switch at each
   end, spring closed: de-energised, it closes. *)

TYPE
  Valve : STRUCT
    Auto        : BOOL; (* TRUE: AutoOpen decides; FALSE: Open and Close *)
    AutoOpen    : BOOL; (* what your logic asks for in auto *)
    Open        : BOOL; (* operator buttons *)
    Close       : BOOL;
    Reset       : BOOL; (* clears a fail-to-open or fail-to-close *)
    TravelSec   : DINT := 10; (* seconds it may take to open or close: a
                  solenoid valve takes a few, a motor valve a minute or more.
                  Set it for one valve with init: on its tag; 0 means 10 *)
    OpenCmd     : BOOL; (* to the solenoid or actuator *)
    OpenedFb    : BOOL; (* open limit switch *)
    ClosedFb    : BOOL; (* closed limit switch *)
    PositionPct : REAL; (* what the symbol draws: 100 open, 0 closed, 50 between;
                  a position transmitter replaces it *)
    FailToOpen  : BOOL; (* told to open and did not, within TravelSec *)
    FailToClose : BOOL; (* told to close and did not, within TravelSec *)
    Fault       : BOOL; (* either of them *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK ValveControl
(* Hand or auto, open and close, and fail to travel. A fault drops the open
   request, so the valve closes: in hand the operator presses Open again after
   it clears. Open and Reset act on the press, not while held. A valve that
   still is not closed faults again at once after Reset. *)
VAR_IN_OUT
    v : Valve;
END_VAR
VAR
    request : BOOL;
    open    : R_TRIG; (* a held button acts once *)
    reset   : R_TRIG;
    noOpen  : TON;
    noClose : TON;
    limit   : TIME;
END_VAR

open(CLK := v.Open);
reset(CLK := v.Reset);
IF v.Auto THEN
    request := v.AutoOpen;
ELSIF v.Close THEN
    request := FALSE;
ELSIF open.Q THEN
    request := TRUE;
END_IF;

IF reset.Q THEN
    v.FailToOpen := FALSE;
    v.FailToClose := FALSE;
END_IF;
IF v.TravelSec > 0 THEN
    limit := DINT_TO_TIME(v.TravelSec * 1000);
ELSE
    limit := T#10s;
END_IF;
noOpen(IN := v.OpenCmd AND NOT v.OpenedFb, PT := limit);
noClose(IN := NOT v.OpenCmd AND NOT v.ClosedFb, PT := limit);
IF noOpen.Q THEN
    v.FailToOpen := TRUE;
END_IF;
IF noClose.Q THEN
    v.FailToClose := TRUE;
END_IF;
v.Fault := v.FailToOpen OR v.FailToClose;
IF v.Fault THEN
    request := FALSE;
END_IF;
v.OpenCmd := request;
IF v.OpenedFb AND NOT v.ClosedFb THEN
    v.PositionPct := 100.0;
ELSIF v.ClosedFb AND NOT v.OpenedFb THEN
    v.PositionPct := 0.0;
ELSE
    v.PositionPct := 50.0;
END_IF;
END_FUNCTION_BLOCK
