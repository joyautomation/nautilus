PROGRAM Sequence
(* Blend skid TK-301: dose A, dose B, heat and mix, transfer, back to Idle.
   One flag per step (the flag is the step); the sequence only asks (ReqDoseA,
   ReqHeat, ...) and interlocks.ld decides whether anything runs. Abort drains
   the tank without counting the batch; Hold and E-stop freeze it in place. *)

IF SeqIdle THEN
    IF StartPB AND ESTOP_OK THEN
        SeqIdle := FALSE;
        ReqDoseA := TRUE;
    END_IF;
ELSIF ReqDoseA THEN
    IF AbortPB THEN
        ReqDoseA := FALSE;
        ReqAbortDrain := TRUE;
    ELSIF DoseA_Gal >= DoseA_SP AND NOT SeqFrozen THEN
        ReqDoseA := FALSE;
        ReqDoseB := TRUE;
    END_IF;
ELSIF ReqDoseB THEN
    IF AbortPB THEN
        ReqDoseB := FALSE;
        ReqAbortDrain := TRUE;
    ELSIF DoseB_Gal >= DoseB_SP AND NOT SeqFrozen THEN
        ReqDoseB := FALSE;
        ReqHeat := TRUE;
    END_IF;
ELSIF ReqHeat THEN
    IF AbortPB THEN
        ReqHeat := FALSE;
        ReqAbortDrain := TRUE;
    ELSIF SoakDone AND NOT SeqFrozen THEN
        ReqHeat := FALSE;
        ReqTransfer := TRUE;
    END_IF;
ELSIF ReqTransfer THEN
    IF AbortPB THEN
        ReqTransfer := FALSE;
        ReqAbortDrain := TRUE;
    ELSIF NOT LSL301 AND NOT SeqFrozen THEN
        ReqTransfer := FALSE;
        SeqIdle := TRUE;
        BatchCount := BatchCount + 1;
    END_IF;
ELSIF ReqAbortDrain THEN
    IF NOT LSL301 THEN
        ReqAbortDrain := FALSE;
        SeqIdle := TRUE;
    END_IF;
END_IF;
END_PROGRAM
