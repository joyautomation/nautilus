(* naut equipment template: Valve, the bench simulator. It plays the field:
   two seconds after the command changes (half a second under the TravelTime when
   that is sooner), the matching limit switch makes.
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

opening(IN := v.OpenCmd, PT := MIN(T#2s, v.TravelTime - T#500ms));
closing(IN := NOT v.OpenCmd, PT := MIN(T#2s, v.TravelTime - T#500ms));
v.OpenedFb := opening.Q;
v.ClosedFb := closing.Q;
END_FUNCTION_BLOCK
