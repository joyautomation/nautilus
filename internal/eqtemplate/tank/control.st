(* naut equipment template: Tank. A copy that is now the project's own:
   change what your tanks need. A storage tank with one level transmitter,
   its signal scaled to % and to engineering units, and four level alarms. *)

TYPE
  Tank : STRUCT
    LTRaw       : REAL := 12.0; (* the level transmitter's signal, as your
                  input card delivers it: mA here *)
    RawMin      : REAL := 4.0;  (* the signal at an empty tank ... *)
    RawMax      : REAL := 20.0; (* ... and at a full one. Set them, and EuMin
                  and EuMax, for one tank with init: on its tag *)
    EuMin       : REAL := 0.0;  (* the level at RawMin, in your units (m) *)
    EuMax       : REAL := 5.0;  (* the level at RawMax *)
    LTPct       : REAL; (* the transmitter's level, 0 to 100 *)
    LTLevel     : REAL; (* the transmitter's level, EuMin to EuMax *)
    HighHighPct : REAL := 90.0; (* the alarm limits, in % *)
    HighPct     : REAL := 80.0;
    LowPct      : REAL := 20.0;
    LowLowPct   : REAL := 10.0;
    DeadbandPct : REAL := 2.0;  (* how far back past its limit the level goes
                  before an alarm clears *)
    HighHigh    : BOOL; (* at or above HighHighPct *)
    High        : BOOL; (* at or above HighPct *)
    Low         : BOOL; (* at or below LowPct *)
    LowLow      : BOOL; (* at or below LowLowPct *)
    Alarm       : BOOL; (* any of the four: the symbol's liquid draws it *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK TankControl
(* Scales the level transmitter's signal and raises the level alarms. A signal
   beyond the range reads as the end of it, so a broken wire shows as
   low-low. *)
VAR_IN_OUT
    tk : Tank;
END_VAR
VAR
    span : REAL;
    part : REAL; (* the level as 0 to 1 of the range *)
END_VAR

span := tk.RawMax - tk.RawMin;
IF span <> 0.0 THEN
    part := (tk.LTRaw - tk.RawMin) / span;
ELSE
    part := 0.0;
END_IF;
IF part > 1.0 THEN
    part := 1.0;
ELSIF part < 0.0 THEN
    part := 0.0;
END_IF;
tk.LTPct := part * 100.0;
tk.LTLevel := tk.EuMin + part * (tk.EuMax - tk.EuMin);

IF tk.LTPct >= tk.HighHighPct THEN
    tk.HighHigh := TRUE;
ELSIF tk.LTPct < tk.HighHighPct - tk.DeadbandPct THEN
    tk.HighHigh := FALSE;
END_IF;
IF tk.LTPct >= tk.HighPct THEN
    tk.High := TRUE;
ELSIF tk.LTPct < tk.HighPct - tk.DeadbandPct THEN
    tk.High := FALSE;
END_IF;
IF tk.LTPct <= tk.LowPct THEN
    tk.Low := TRUE;
ELSIF tk.LTPct > tk.LowPct + tk.DeadbandPct THEN
    tk.Low := FALSE;
END_IF;
IF tk.LTPct <= tk.LowLowPct THEN
    tk.LowLow := TRUE;
ELSIF tk.LTPct > tk.LowLowPct + tk.DeadbandPct THEN
    tk.LowLow := FALSE;
END_IF;
tk.Alarm := tk.HighHigh OR tk.High OR tk.Low OR tk.LowLow;
END_FUNCTION_BLOCK
