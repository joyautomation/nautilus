(* naut equipment template: Motor, the bench simulator. It plays the drive:
   running a second after the run command (half a second under its StartSec
   when that is sooner), at the speed asked for, drawing current. Take the
   motor's simulator task out of nautilus.yaml once a real drive is wired. *)

FUNCTION_BLOCK MotorSim
VAR_IN_OUT
    m : Motor;
END_VAR
VAR
    spinUp : TON;
    delay  : TIME;
END_VAR

delay := T#1s;
IF m.StartSec > 0 THEN
    delay := MIN(T#1s, DINT_TO_TIME(m.StartSec * 1000) - T#500ms);
END_IF;
spinUp(IN := m.RunCmd AND NOT m.Tripped, PT := delay);
m.Running := spinUp.Q;
IF m.Running THEN
    m.SpeedPct := m.SpeedCmdPct;
    m.Amps := 4.0 + 0.08 * m.SpeedCmdPct;
ELSE
    m.SpeedPct := 0.0;
    m.Amps := 0.0;
END_IF;
END_FUNCTION_BLOCK
