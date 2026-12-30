(* naut equipment template: Loop, the bench simulator: a first-order process
   behind a dead time, driven by the output and read by the transmitter. Take
   the loop's simulator task out of nautilus.yaml once a real transmitter is
   wired. *)

FUNCTION_BLOCK LoopSim
VAR_IN_OUT
    l : Loop;
END_VAR
VAR
    tick : TON;
    stepMs : DINT;
    tauMs : DINT;
    y  : REAL := 50.0; (* the process, in % of the range *)
    d1 : REAL := 50.0; (* the dead time: four steps of it *)
    d2 : REAL := 50.0;
    d3 : REAL := 50.0;
    d4 : REAL := 50.0;
    drive : REAL;
    k : REAL;
END_VAR

stepMs := TIME_TO_DINT(l.SimDead) / 4;
IF stepMs < 100 THEN
    stepMs := 100;
END_IF;
tauMs := TIME_TO_DINT(l.SimTau);
IF tauMs < stepMs THEN
    tauMs := stepMs;
END_IF;
tick(IN := NOT tick.Q, PT := DINT_TO_TIME(stepMs));
IF tick.Q THEN
    drive := l.OutPct;
    IF l.Direct THEN
        drive := 100.0 - drive;
    END_IF;
    k := DINT_TO_REAL(stepMs) / DINT_TO_REAL(tauMs);
    y := y + k * (d4 - y);
    d4 := d3;
    d3 := d2;
    d2 := d1;
    d1 := drive;
END_IF;
l.Raw := l.RawLo + y / 100.0 * (l.RawHi - l.RawLo);
END_FUNCTION_BLOCK
