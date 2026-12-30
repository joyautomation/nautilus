(* naut equipment template: Motor, the bench simulator. It plays the drive:
   running half a second after the run command (inside the shortest
   StartTime), at the speed asked for, drawing current. Take the
   motor's simulator task out of nautilus.yaml once a real drive is wired. *)

FUNCTION_BLOCK MotorSim
VAR_IN_OUT
    m : Motor;
END_VAR
VAR
    spinUp : TON;
END_VAR

spinUp(IN := m.RunCmd AND NOT m.Tripped, PT := T#500ms);
m.Running := spinUp.Q;
IF m.Running THEN
    m.SpeedPct := m.SpeedCmdPct;
    m.Amps := 4.0 + 0.08 * m.SpeedCmdPct;
ELSE
    m.SpeedPct := 0.0;
    m.Amps := 0.0;
END_IF;
END_FUNCTION_BLOCK
