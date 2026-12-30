(* naut equipment template: VFDPump, the bench simulator. It plays the drive
   and the line: running half a second after the run command, at the speed
   asked for, with a flow (0 to 100) and a pressure (0 to 4) that follow the
   speed. Take the pump's simulator task out of nautilus.yaml once a real
   drive is wired. *)

FUNCTION_BLOCK VFDPumpSim
VAR_IN_OUT
    p : VFDPump;
END_VAR
VAR
    spinUp : TON;
END_VAR

spinUp(IN := p.RunCmd AND NOT p.Tripped, PT := T#500ms);
p.Running := spinUp.Q;
IF p.Running THEN
    p.SpeedPct := p.SpeedCmdPct;
    p.Amps := 4.0 + 0.08 * p.SpeedCmdPct;
ELSE
    p.SpeedPct := 0.0;
    p.Amps := 0.0;
END_IF;
p.Flow := p.SpeedPct;
p.Pressure := 0.04 * p.SpeedPct;
END_FUNCTION_BLOCK
