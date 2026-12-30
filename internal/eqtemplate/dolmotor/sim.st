(* naut equipment template: DOLMotor, the bench simulator. It plays the
   contactor: running half a second after the run command (inside the
   shortest StartTime), drawing current. Take the motor's simulator task out
   of nautilus.yaml once a real starter is wired. *)

FUNCTION_BLOCK DOLMotorSim
VAR_IN_OUT
    m : DOLMotor;
END_VAR
VAR
    pullIn : TON;
END_VAR

pullIn(IN := m.RunCmd AND NOT m.Tripped, PT := T#500ms);
m.Running := pullIn.Q;
IF m.Running THEN
    m.Amps := 12.0;
ELSE
    m.Amps := 0.0;
END_IF;
END_FUNCTION_BLOCK
