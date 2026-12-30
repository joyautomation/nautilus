(* naut equipment template: Conveyor, the bench simulator. It plays the
   zero-speed switch: the belt moves half a second after the run command, so
   on the bench a StartTime must be longer than that. Take the conveyor's simulator task out of
   nautilus.yaml once a real switch is wired. *)

FUNCTION_BLOCK ConveyorSim
VAR_IN_OUT
    c : Conveyor;
END_VAR
VAR
    spinUp : TON;
END_VAR

spinUp(IN := c.RunCmd, PT := T#500ms);
c.Moving := spinUp.Q;
END_FUNCTION_BLOCK
