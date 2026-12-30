(* naut equipment template: PeristalticPump, the bench simulator. It plays the
   drive: running half a second after the run command, at the speed asked for,
   drawing current. It never leaks: set TubeLeak by hand to try the trip.
   Take the pump's simulator task out of nautilus.yaml once a real drive is
   wired. *)

FUNCTION_BLOCK PeristalticPumpSim
VAR_IN_OUT
    p : PeristalticPump;
END_VAR
VAR
    spinUp : TON;
END_VAR

spinUp(IN := p.RunCmd AND NOT p.Tripped, PT := T#500ms);
p.Running := spinUp.Q;
IF p.Running THEN
    p.SpeedPct := p.SpeedCmdPct;
    p.Amps := 1.0 + 0.02 * p.SpeedCmdPct;
ELSE
    p.SpeedPct := 0.0;
    p.Amps := 0.0;
END_IF;
END_FUNCTION_BLOCK
