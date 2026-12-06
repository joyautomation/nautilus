PROGRAM Station
(* DT-2: fill valve, transfer pump, alarms and trips (R1-R9). *)
VAR
    fillOn   : BOOL;
    pumpOn   : BOOL;
    fail     : BOOL;
    lslOpen  : BOOL;
    bypass   : BOOL;
    bypassTm : TON;
END_VAR

fail := LT201 < -2.0;
LT201_Fail := fail;
HiLevelAlm := LT201 >= LevelHiAlm;

(* LSL201 is normally closed (I/O list): FALSE is the low-low condition *)
lslOpen := NOT LSL201;

IF LSHH201 THEN
    HHTrip := TRUE;
ELSIF AlarmReset THEN
    HHTrip := FALSE;
END_IF;
IF lslOpen THEN
    LSLTrip := TRUE;
ELSIF AlarmReset THEN
    LSLTrip := FALSE;
END_IF;

(* R7: the bypass holds for at most 10 minutes *)
bypassTm(IN := HHBypass, PT := T#10M);
bypass := HHBypass AND NOT bypassTm.Q;

IF NOT AutoSel OR fail OR ((HHTrip OR LSHH201) AND NOT bypass) THEN
    fillOn := FALSE;
ELSIF LT201 <= FillStart THEN
    fillOn := TRUE;
ELSIF LT201 >= FillStop THEN
    fillOn := FALSE;
END_IF;
XV201 := fillOn;

(* StopPB is normally closed: FALSE is a press or a broken wire *)
IF AutoSel THEN
    IF NOT StopPB OR fail OR LSLTrip OR lslOpen OR LT201 <= PumpStopLvl THEN
        pumpOn := FALSE;
    ELSIF StartPB THEN
        pumpOn := TRUE;
    END_IF;
ELSE
    pumpOn := FALSE;
END_IF;
P201_Run := pumpOn OR (NOT AutoSel AND P201_Hand AND NOT LSLTrip AND NOT lslOpen);

XA201 := HiLevelAlm OR HHTrip OR LSLTrip OR fail;
END_PROGRAM
