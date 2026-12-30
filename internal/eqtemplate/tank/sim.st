(* naut equipment template: Tank, the bench simulator. It plays the field:
   water flows in all the time, and an outlet drains it from 70 % down to
   30 %, so the level moves and stays between its alarms. It counts on the
   100 ms task it is added with. Take the tank's simulator task out of
   nautilus.yaml once a real transmitter is wired. *)

FUNCTION_BLOCK TankSim
VAR_IN_OUT
    tk : Tank;
END_VAR
VAR
    level    : REAL := 50.0; (* % *)
    draining : BOOL;
    outflow  : REAL;
END_VAR

IF level >= 70.0 THEN
    draining := TRUE;
ELSIF level <= 30.0 THEN
    draining := FALSE;
END_IF;
IF draining THEN
    outflow := 0.4;
ELSE
    outflow := 0.0;
END_IF;
level := level + 0.2 - outflow;
tk.LTRaw := tk.RawMin + level / 100.0 * (tk.RawMax - tk.RawMin);
END_FUNCTION_BLOCK
