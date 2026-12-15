PROGRAM Seal
VAR_EXTERNAL
    StartPB : BOOL;
    StopPB  : BOOL;
    Motor   : BOOL;
    Run     : BOOL;
END_VAR
VAR
    t1 : TON;
END_VAR
LD
  RUNG seal (* start, seal in, stop *)
    [ StartPB | Motor ] /StopPB ( Motor )

  RUNG
    Motor t1:TON(PT := T#2S) ( Run )

  RUNG seal
    StopPB ( Run )
END_LD
END_PROGRAM
