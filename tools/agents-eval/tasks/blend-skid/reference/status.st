PROGRAM Status
(* BatchStep for the operator screen: which part of the sequence is active. *)
IF ReqDoseA THEN
    BatchStep := 1;
ELSIF ReqDoseB THEN
    BatchStep := 2;
ELSIF ReqHeat THEN
    BatchStep := 3;
ELSIF ReqTransfer THEN
    BatchStep := 4;
ELSIF ReqAbortDrain THEN
    BatchStep := 5;
ELSE
    BatchStep := 0;
END_IF;
END_PROGRAM
