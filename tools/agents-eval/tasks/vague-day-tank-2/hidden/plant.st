PROGRAM DayTankPlant
(* The hidden plant for vague-day-tank-2: DT-2 as an integrator. The fill valve
   adds 0.8 %/s, the pump removes 1.0 %/s. LT201 is its own state, so a test
   that gives LT201 sets the starting level. *)
VAR_EXTERNAL
    LT201    : REAL;
    LSL201   : BOOL;
    LSHH201  : BOOL;
    XV201    : BOOL;
    P201_Run : BOOL;
END_VAR
VAR
    lvl : REAL;
END_VAR
lvl := LT201;
IF XV201 THEN lvl := lvl + 0.08; END_IF;
IF P201_Run THEN lvl := lvl - 0.1; END_IF;
IF lvl > 100.0 THEN lvl := 100.0; END_IF;
IF lvl < 0.0 THEN lvl := 0.0; END_IF;
LT201 := lvl;
LSL201 := lvl > 5.0;   (* normally closed: TRUE = above the low-low mark *)
LSHH201 := lvl >= 95.0;
END_PROGRAM
