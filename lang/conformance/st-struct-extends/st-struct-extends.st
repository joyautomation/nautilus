PROGRAM ExtendsSt
VAR_EXTERNAL
    Go     : BOOL;
    P1     : Pump;
    S1     : Skid;
    st_Sum : REAL;
END_VAR
IF Go THEN
    P1.Run := TRUE;
    S1.Run := TRUE;
    P1.Flow := P1.Speed * 2.0;
    S1.Flow := S1.Speed * 3.0;
END_IF;
st_Sum := S1.Speed + S1.Flow + TO_REAL(S1.Tag);
END_PROGRAM
