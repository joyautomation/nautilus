(* naut equipment template: Loop. A copy that is now the project's own:
   change what your loops need. One analog control loop: a transmitter in
   engineering units, the PID block, manual, auto and cascade, high, low and
   deviation alarms. *)

TYPE
  Loop : STRUCT
    Mode      : DINT := 1; (* 0 manual, 1 auto, 2 cascade *)
    Raw       : REAL := 12.0; (* transmitter signal, in RawLo..RawHi *)
    RawLo     : REAL := 4.0; (* 4..20 mA by default *)
    RawHi     : REAL := 20.0;
    PvLo      : REAL := 0.0; (* what RawLo and RawHi read, in your units *)
    PvHi      : REAL := 100.0;
    Pv        : REAL; (* process value, in your units *)
    Sp        : REAL := 50.0; (* setpoint: the operator's in auto, CascadeSp's
                  in cascade *)
    CascadeSp : REAL := 50.0; (* from the controller above this one *)
    ManPct    : REAL := 50.0; (* output asked for in manual; follows the output
                  in auto, so going to manual does not move it *)
    OutPct    : REAL := 50.0; (* to the valve or drive *)
    OutMin    : REAL := 0.0;
    OutMax    : REAL := 100.0;
    Gain      : REAL := 1.0; (* proportional gain; 0 means 1 *)
    Ti        : TIME := T#10s; (* integral time; T#0s turns integral action
                  off, and going to auto then bumps *)
    Td        : TIME := T#0s; (* derivative time *)
    Direct    : BOOL; (* TRUE: the output rises when the value is above the
                  setpoint, as for cooling *)
    HiLimit   : REAL := 90.0;
    LoLimit   : REAL := 10.0;
    DevLimit  : REAL := 15.0; (* distance from the setpoint that alarms *)
    Deadband  : REAL := 2.0; (* how far back before an alarm clears *)
    DevDelay  : TIME := T#30s; (* so that a setpoint change does not alarm *)
    PvHigh    : BOOL;
    PvLow     : BOOL;
    Deviation : BOOL;
    Alarm     : BOOL; (* any of the three *)
    SimTau    : TIME := T#5s; (* bench only: how slowly the process answers *)
    SimDead   : TIME := T#1s; (* bench only: how long before it starts to *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK LoopControl
(* Scaling, the PID, the three alarms. The mode is one number, so a change of
   mode is one write. *)
VAR_IN_OUT
    l : Loop;
END_VAR
VAR
    pid      : PID;
    devTimer : TON;
    kp       : REAL;
    ki       : REAL;
    kd       : REAL;
    err      : REAL;
    ms       : DINT;
    lastKp   : REAL; (* the tuning of the scan before *)
    lastKi   : REAL;
    devClear : REAL;
END_VAR

IF l.RawHi <> l.RawLo THEN
    l.Pv := l.PvLo + (l.Raw - l.RawLo) * (l.PvHi - l.PvLo) / (l.RawHi - l.RawLo);
END_IF;
(* The setpoint follows the cascade, so leaving cascade keeps it. Out of
   cascade CascadeSp follows the setpoint, so entering it moves nothing until
   the controller above writes. *)
IF l.Mode = 2 THEN
    l.Sp := l.CascadeSp;
ELSE
    l.CascadeSp := l.Sp;
END_IF;

IF l.Gain > 0.0 THEN
    kp := l.Gain;
ELSE
    kp := 1.0;
END_IF;
IF l.Ti > T#0s THEN
    ms := TIME_TO_DINT(l.Ti);
    ki := 1000.0 / DINT_TO_REAL(ms);
ELSE
    ki := 0.0;
END_IF;
ms := TIME_TO_DINT(l.Td);
kd := DINT_TO_REAL(ms) / 1000.0;
(* The PID keeps its integral when the tuning changes, which would step the
   output; one scan in manual starts it again from where the output is. *)
pid(AUTO := l.Mode >= 1 AND kp = lastKp AND ki = lastKi, PV := l.Pv, SP := l.Sp, KP := kp, KI := ki, KD := kd,
    CV_MAN := l.ManPct, CV_MIN := l.OutMin, CV_MAX := l.OutMax, DIRECT := l.Direct);
l.OutPct := pid.CV;
lastKp := kp;
lastKi := ki;
IF l.Mode >= 1 THEN
    l.ManPct := l.OutPct;
END_IF;

IF l.Pv > l.HiLimit THEN
    l.PvHigh := TRUE;
ELSIF l.Pv < l.HiLimit - l.Deadband THEN
    l.PvHigh := FALSE;
END_IF;
IF l.Pv < l.LoLimit THEN
    l.PvLow := TRUE;
ELSIF l.Pv > l.LoLimit + l.Deadband THEN
    l.PvLow := FALSE;
END_IF;
err := l.Sp - l.Pv;
IF err < 0.0 THEN
    err := -err;
END_IF;
(* a limit inside the deadband still clears: at half of it *)
devClear := l.DevLimit - l.Deadband;
IF devClear < l.DevLimit / 2.0 THEN
    devClear := l.DevLimit / 2.0;
END_IF;
(* in manual nobody is following the setpoint *)
devTimer(IN := l.Mode >= 1 AND err > l.DevLimit, PT := l.DevDelay);
IF devTimer.Q THEN
    l.Deviation := TRUE;
ELSIF l.Mode < 1 OR err <= devClear THEN
    l.Deviation := FALSE;
END_IF;
l.Alarm := l.PvHigh OR l.PvLow OR l.Deviation;
END_FUNCTION_BLOCK
