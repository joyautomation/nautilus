(* naut equipment template: Pump, the bench simulator. It plays the field:
   feedback a second after the run command, and current while running. Take
   the pump's simulator task out of nautilus.yaml once a real pump is wired. *)

FUNCTION_BLOCK PumpSim
VAR_IN_OUT
    p : Pump;
END_VAR
VAR
    spinUp : TON;
END_VAR

spinUp(IN := p.RunCmd AND NOT p.Tripped, PT := T#1s);
p.Running := spinUp.Q;
IF p.Running THEN
    p.Amps := 12.0;
ELSE
    p.Amps := 0.0;
END_IF;
END_FUNCTION_BLOCK
