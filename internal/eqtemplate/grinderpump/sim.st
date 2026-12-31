(* naut equipment template: GrinderPump, the bench simulator. It plays the
   field: feedback a second after either run command, and current while
   running. It never jams: suspend it and set Amps to try the sequence.
   Take the pump's simulator task out of nautilus.yaml once a real pump is
   wired. *)

FUNCTION_BLOCK GrinderPumpSim
VAR_IN_OUT
    p : GrinderPump;
END_VAR
VAR
    spinUp : TON;
END_VAR

spinUp(IN := (p.RunCmd OR p.RevCmd) AND NOT p.Tripped, PT := T#1s);
p.Running := spinUp.Q;
IF p.Running THEN
    p.Amps := 12.0;
ELSE
    p.Amps := 0.0;
END_IF;
END_FUNCTION_BLOCK
