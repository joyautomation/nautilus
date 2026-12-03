PROGRAM Totals
(* Dose totalizers (gallons from gpm, 0.1 s scan) and the soak clock. Both
   dose totals clear as a new batch starts and keep their value after it. *)
VAR
    wasIdle : BOOL; (* the chart has been in Idle since the last batch started *)
END_VAR

IF SeqIdle THEN
    wasIdle := TRUE;
END_IF;

IF ReqDoseA AND wasIdle THEN
    DoseA_Gal := 0.0;
    DoseB_Gal := 0.0;
    SoakElapsed := 0.0;
    wasIdle := FALSE;
ELSE
    IF XV311_Cmd THEN
        DoseA_Gal := DoseA_Gal + FT311 * 0.1 / 60.0;
    END_IF;
    IF XV312_Cmd THEN
        DoseB_Gal := DoseB_Gal + FT312 * 0.1 / 60.0;
    END_IF;
    IF SoakRun THEN
        SoakElapsed := SoakElapsed + 0.1;
    END_IF;
END_IF;
END_PROGRAM
