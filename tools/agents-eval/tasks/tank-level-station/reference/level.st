PROGRAM Level
(* TK-1 level loop, modes, alarms and trips (R1-R8). *)
VAR
    lic     : PID;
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

(* R1-R3: the loop; the PID block's integral follows the manual output, so
   Manual to Auto does not bump. *)
lic(AUTO := AutoSel, PV := LT101, SP := sp, KP := LevelKp, KI := LevelKi,
    CV_MAN := ManOut, CV_MIN := 0.0, CV_MAX := 100.0, DIRECT := FALSE);
IF HiHiTrip OR fail THEN
    LCV101_Out := 0.0;
ELSE
    LCV101_Out := lic.CV;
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
