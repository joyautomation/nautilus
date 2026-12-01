PROGRAM Main
VAR_EXTERNAL
  W : WORD;
  st_Dec : DINT; st_Hex : LWORD; st_Bin : DINT; st_Typed : DINT;
  st_TDec : DINT; st_Real : LREAL; st_Bit15 : BOOL;
END_VAR
  st_Dec := 1_000_000;
  st_Hex := 16#FFFF_FFFF;
  st_Bin := 2#1010_1010;
  st_Typed := DINT#16#FF_FF;
  st_TDec := DINT#1_000;
  st_Real := 1_000.5;
  st_Bit15 := W.1_5;
END_PROGRAM
