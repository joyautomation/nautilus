(* One duty pump: Hand-Off-Auto, its VFD fault, fail-to-run supervision.
   Instantiated once per pump in duty.ld. *)

FUNCTION_BLOCK PumpCtl
VAR_INPUT
    Auto     : BOOL; (* selector in Auto *)
    Hand     : BOOL; (* selector in Hand *)
    AutoCall : BOOL; (* the duty logic wants this pump *)
    Running  : BOOL; (* VFD running relay *)
    Fault    : BOOL; (* VFD fault relay *)
    EstopOk  : BOOL; (* emergency stop circuit healthy *)
    Reset    : BOOL; (* alarm reset push button *)
END_VAR
VAR_OUTPUT
    RunCmd    : BOOL;
    AutoRun   : BOOL;
    HandRun   : BOOL;
    FailToRun : BOOL;
END_VAR
VAR
    ftrTmr : TON; (* commanded, no running relay for 10 s *)
END_VAR
LD
  RUNG autorun (* Auto runs only when called, and never through a fault or a stop *)
    Auto AutoCall EstopOk /Fault /FailToRun ( AutoRun )

  RUNG handrun (* Hand ignores the duty logic but not the stop or the drive's faults *)
    Hand /Auto EstopOk /Fault /FailToRun ( HandRun )

  RUNG runcmd (* either mode drives the VFD *)
    [ AutoRun | HandRun ] ( RunCmd )

  RUNG failtorun (* a run command the drive never confirms *)
    RunCmd /Running ftrTmr:TON(PT := T#10S) ( S FailToRun )

  RUNG ftrreset (* the operator clears it to let the pump try again *)
    Reset ( R FailToRun )
END_LD
END_FUNCTION_BLOCK
