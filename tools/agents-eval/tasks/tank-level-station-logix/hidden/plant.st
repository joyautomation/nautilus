PROGRAM TankPlant
(* The hidden plant for tank-level-station: TK-1 as an integrator. The valve
   fills it, the outlet demand drains it, 0.05 %/s per % of difference.
   LT101 is its own state, so a test that gives LT101 sets the starting level. *)
VAR_EXTERNAL
    LT101       : REAL;
    FIT102      : REAL;
    LSHH101     : BOOL;
    LCV101_Out  : REAL;
END_VAR
VAR
    lvl : REAL;
END_VAR
lvl := LT101 + 0.05 * (LCV101_Out - FIT102) * 0.1;
IF lvl > 100.0 THEN lvl := 100.0; END_IF;
IF lvl < 0.0 THEN lvl := 0.0; END_IF;
LT101 := lvl;
LSHH101 := lvl >= 95.0;
END_PROGRAM
