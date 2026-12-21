PROGRAM TonrPeriod
(* A self-resetting TONR, t:TONR(IN := TRUE, PT := p, Reset := t.Q), as the
   controller runs XIC(t.DN)RES(t) beside a TON, at 20 ms a scan: it starts
   again in the call that resets it, so DN comes every ceil(PT/scan) + 1 scans.
   gN is the scans between the last two DN scans. h holds Reset for four
   scans with IN on. *)
VAR_EXTERNAL
    HoldReset : BOOL;
    g200 : DINT;
    g210 : DINT;
    g1   : DINT;
    h_Q  : BOOL;
    h_ET : TIME;
END_VAR
VAR
    k  : DINT;
    p0 : DINT;
    p1 : DINT;
    p2 : DINT;
    a  : TONR;
    b  : TONR;
    c  : TONR;
    h  : TONR;
END_VAR

k := k + 1;
a(IN := TRUE, PT := T#200ms, Reset := a.Q);
IF a.Q THEN g200 := k - p0; p0 := k; END_IF;
b(IN := TRUE, PT := T#210ms, Reset := b.Q);
IF b.Q THEN g210 := k - p1; p1 := k; END_IF;
c(IN := TRUE, PT := T#1ms, Reset := c.Q);
IF c.Q THEN g1 := k - p2; p2 := k; END_IF;
h(IN := TRUE, PT := T#200ms, Reset := HoldReset);
h_Q := h.Q;
h_ET := h.ET;
END_PROGRAM
