PROGRAM Level
(* TK-1 level loop, modes, alarms and trips (R1-R8). *)
VAR
    err     : REAL;
    integ   : REAL;
    cv      : REAL;
    devTmr  : TON;
    fail    : BOOL;
    outside : BOOL;
    sp      : REAL;
END_VAR

(* R7: the setpoint the loop uses *)
sp := LevelSP;
IF sp < 10.0 THEN sp := 10.0; END_IF;
IF sp > 90.0 THEN sp := 90.0; END_IF;
LevelSP_Eff := sp;

(* R6: transmitter failure follows the signal *)
fail := LT101 < -2.0;
LT101_Fail := fail;

(* R5: high-high trip, latched *)
IF LSHH101 THEN
    HiHiTrip := TRUE;
ELSIF AlarmReset THEN
    HiHiTrip := FALSE;
END_IF;

(* R1-R3: a hand-written PI loop (reverse acting: more valve when the level
   is below setpoint). In Manual the integral follows the operator's output
   less the P term, so Manual to Auto does not bump. *)
err := sp - LT101;
IF AutoSel THEN
    integ := integ + LevelKi * err * 0.1;
    cv := LevelKp * err + integ;
    IF cv > 100.0 THEN
        cv := 100.0;
        integ := 100.0 - LevelKp * err;
    ELSIF cv < 0.0 THEN
        cv := 0.0;
        integ := 0.0 - LevelKp * err;
    END_IF;
ELSE
    cv := ManOut;
    IF cv > 100.0 THEN cv := 100.0; END_IF;
    IF cv < 0.0 THEN cv := 0.0; END_IF;
    integ := cv - LevelKp * err;
END_IF;
IF HiHiTrip OR fail THEN
    LCV101_Out := 0.0;
ELSE
    LCV101_Out := cv;
END_IF;

(* R4: deviation alarm, latched, reset only with the level inside the band *)
outside := AutoSel AND NOT fail AND (ABS(LT101 - sp) > DevBand);
devTmr(IN := outside, PT := T#10S);
IF devTmr.Q THEN
    LevelDevAlm := TRUE;
ELSIF AlarmReset AND NOT outside THEN
    LevelDevAlm := FALSE;
END_IF;

(* R8 *)
XA101 := LevelDevAlm OR HiHiTrip OR fail;
END_PROGRAM
