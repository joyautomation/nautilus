(* The Logix dialect: blocks with Allen-Bradley semantics, written once in
   nautilus so the runtime, the Logix writer and the L5X importer share the
   definition. A project opts in with `dialect: logix` in nautilus.yaml.

   TONR is a TON with a Reset pin — the Logix idiom `XIC(x)RES(t)` beside a
   `TON(t)`: while Reset is TRUE the accumulated time and Q are cleared, and
   a TON that is still enabled starts again in that same call (on the
   controller the TON after a RES starts at once: ET 0, running), so a held
   Reset with IN TRUE reads ET 0, Q FALSE every scan; otherwise it times
   like a TON. The free-running pulse `XIC(t.DN)RES(t)`
   is `t:TONR(PT := T#1S, Reset := t.Q)`. The Logix writer emits it as a
   TON with a RES rung ahead of the timer's rung. *)
FUNCTION_BLOCK TONR
VAR_INPUT
    IN    : BOOL;
    PT    : TIME;
    Reset : BOOL;
END_VAR
VAR_OUTPUT
    Q  : BOOL;
    ET : TIME;
END_VAR
VAR
    t : TON;
END_VAR
IF Reset THEN
    t(IN := FALSE, PT := PT);
END_IF;
t(IN := IN, PT := PT);
Q := t.Q AND NOT Reset;
ET := t.ET;
END_FUNCTION_BLOCK
