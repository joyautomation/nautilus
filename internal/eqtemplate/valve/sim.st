(* naut equipment template: Valve, the bench simulator. It plays the field:
   two seconds after the command changes, the matching limit switch makes.
   Take the valve's simulator task out of nautilus.yaml once a real valve is
   wired. *)

FUNCTION_BLOCK ValveSim
VAR_IN_OUT
    v : Valve;
END_VAR
VAR
    opening : TON;
    closing : TON;
END_VAR

opening(IN := v.OpenCmd, PT := T#2s);
closing(IN := NOT v.OpenCmd, PT := T#2s);
v.OpenedFb := opening.Q;
v.ClosedFb := closing.Q;
END_FUNCTION_BLOCK
