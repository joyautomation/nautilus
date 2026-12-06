PROGRAM Station
(* DT-2: fill valve, transfer pump, alarms and trips (R1-R7). *)
VAR
    fillOn : BOOL;
    pumpOn : BOOL;
    fail   : BOOL;
END_VAR

(* R4 *)
fail := LT201 < -2.0;
LT201_Fail := fail;

(* R3 *)
HiLevelAlm := LT201 >= LevelHiAlm;

(* R5, R6: latched trips; a reset clears one only once its switch is FALSE *)
IF LSHH201 THEN
    HHTrip := TRUE;
ELSIF AlarmReset THEN
    HHTrip := FALSE;
END_IF;
IF LSL201 THEN
    LSLTrip := TRUE;
ELSIF AlarmReset THEN
    LSLTrip := FALSE;
END_IF;

(* R1: fill; the trips and a failed transmitter close the valve *)
IF NOT AutoSel OR fail OR HHTrip OR LSHH201 THEN
    fillOn := FALSE;
ELSIF LT201 <= FillStart THEN
    fillOn := TRUE;
ELSIF LT201 >= FillStop THEN
    fillOn := FALSE;
END_IF;
XV201 := fillOn;

(* R2: Auto pump with seal-in; a trip drops it and only a new Start restarts it *)
IF AutoSel THEN
    IF StopPB OR fail OR LSLTrip OR LSL201 OR LT201 <= PumpStopLvl THEN
        pumpOn := FALSE;
    ELSIF StartPB THEN
        pumpOn := TRUE;
    END_IF;
ELSE
    pumpOn := FALSE;
END_IF;

(* R7: Manual hand switch, but the low-low interlock wins over R7 *)
P201_Run := pumpOn OR (NOT AutoSel AND P201_Hand AND NOT LSLTrip AND NOT LSL201);

XA201 := HiLevelAlm OR HHTrip OR LSLTrip OR fail;
END_PROGRAM
