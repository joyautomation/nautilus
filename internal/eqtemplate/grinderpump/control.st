(* naut equipment template: GrinderPump. A copy that is now the project's own:
   change what your pumps need. A grinder pump on a reversing contactor
   starter. After a jam it reverses and restarts by itself up to 3 times
   (MaxRetries). General engineering practice, not taken from a datasheet:
   check it against your pump's, and interlock the two contactors in the
   starter as well. *)

TYPE
  GrinderPump : STRUCT
    Auto        : BOOL; (* TRUE: AutoRun decides; FALSE: Start and Stop *)
    AutoRun     : BOOL; (* what your logic asks for in auto *)
    Start       : BOOL; (* operator buttons *)
    Stop        : BOOL; (* in auto it acts only from a jam until ClearTime of
                  clean running has forgotten it *)
    Reset       : BOOL; (* clears a fail-to-run and a jam trip *)
    JamAmps     : REAL; (* current above this is a jam. 0: off, and there is
                  no jam protection. Set it for each pump with init: *)
    JamTime     : TIME := T#2s; (* how long above JamAmps; T#0s means T#2s *)
    StartDelay  : TIME := T#5s; (* a jam is not looked for this long after a
                  forward start (inrush); T#0s means T#5s *)
    DeadTime    : TIME := T#2s; (* both outputs off between directions;
                  T#0s means T#2s *)
    ReverseTime : TIME := T#5s; (* how long it reverses; T#0s means T#5s *)
    MaxRetries  : DINT := 3; (* reversals before the jam trip *)
    ClearTime   : TIME := T#1m; (* clean forward running that clears Retries;
                  T#0s means T#1m *)
    RunCmd      : BOOL; (* to the forward contactor *)
    RevCmd      : BOOL; (* to the reverse contactor; never on with RunCmd *)
    Running     : BOOL; (* the motor runs, either direction *)
    Amps        : REAL; (* motor current from the field *)
    SpeedPct    : REAL; (* what the symbol spins at *)
    Tripped     : BOOL; (* overload or protection trip from the field *)
    Retries     : DINT; (* reversals for the jam at hand *)
    JamTrip     : BOOL; (* still jammed after the last retry; held until Reset *)
    Held        : BOOL; (* auto is held off after a jam trip, or a fault or
                  Stop during the retries: drop AutoRun, or select hand *)
    FailToRun   : BOOL; (* told to run and did not, within 5 s *)
    Fault       : BOOL; (* tripped, jammed, or failed to run *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK GrinderPumpControl
(* Hand or auto, start and stop and fail to run (lib/EquipmentStartStop.st),
   and the reverse-on-jam sequence. The jam count is a tag of its own,
   {id}_JamCount, handed in as CountWas and back as Count: only it is retained,
   so a pump comes back stopped. *)
VAR_IN_OUT
    p : GrinderPump;
END_VAR
VAR_INPUT
    CountWas : DINT; (* the retained count as it stands *)
END_VAR
VAR_OUTPUT
    Count : DINT; (* jams seen *)
END_VAR
VAR
    run       : EquipmentStartStop;
    cleared   : R_TRIG;
    fwdWas    : TOF; (* true while forward is on, and DeadTime after *)
    revWas    : TOF;
    inrush    : TON;
    jammed    : TON;
    backing   : TON;
    clean     : TON;
    dead      : TIME;
    wait      : TIME;
    reversing : BOOL;
    active    : BOOL;
    over      : BOOL;
END_VAR

(* the timers below read the outputs as the last scan left them *)
IF p.DeadTime > T#0s THEN
    dead := p.DeadTime;
ELSE
    dead := T#2s;
END_IF;
fwdWas(IN := p.RunCmd, PT := dead);
revWas(IN := p.RevCmd, PT := dead);

cleared(CLK := p.Reset);
(* only of a trip: a Reset during the retries must not end them *)
IF cleared.Q AND p.JamTrip THEN
    p.JamTrip := FALSE;
    p.Retries := 0;
END_IF;

IF p.StartDelay > T#0s THEN
    wait := p.StartDelay;
ELSE
    wait := T#5s;
END_IF;
inrush(IN := p.RunCmd, PT := wait);
over := p.JamAmps > 0.0 AND p.Amps > p.JamAmps;
IF p.JamTime > T#0s THEN
    wait := p.JamTime;
ELSE
    wait := T#2s;
END_IF;
jammed(IN := p.RunCmd AND inrush.Q AND over, PT := wait);
Count := CountWas;
IF jammed.Q THEN
    Count := Count + 1;
    IF p.Retries >= p.MaxRetries THEN
        p.JamTrip := TRUE;
    ELSE
        p.Retries := p.Retries + 1;
        reversing := TRUE;
    END_IF;
END_IF;

IF p.ReverseTime > T#0s THEN
    wait := p.ReverseTime;
ELSE
    wait := T#5s;
END_IF;
backing(IN := p.RevCmd, PT := wait);
IF backing.Q THEN
    reversing := FALSE;
END_IF;

IF p.ClearTime > T#0s THEN
    wait := p.ClearTime;
ELSE
    wait := T#1m;
END_IF;
clean(IN := p.RunCmd AND p.Running AND NOT over, PT := wait);
IF clean.Q THEN
    p.Retries := 0;
END_IF;

run(Auto := p.Auto, AutoRun := p.AutoRun AND NOT p.Held, Start := p.Start,
    Stop := p.Stop, Reset := p.Reset, Tripped := p.Tripped OR p.JamTrip,
    Running := p.Running, RunWas := p.RunCmd OR p.RevCmd,
    FailWas := p.FailToRun, FailTime := T#5s);
p.FailToRun := run.FailToRun;
p.Fault := run.Fault;

(* nothing restarts by itself after a jam trip, or a fault or Stop during the
   retries: auto waits for AutoRun to drop first *)
IF p.JamTrip OR ((run.Fault OR p.Stop) AND (reversing OR p.Retries > 0)) THEN
    p.Held := TRUE;
END_IF;
IF NOT p.Auto OR NOT p.AutoRun THEN
    p.Held := FALSE;
END_IF;

active := run.Run AND NOT (p.Auto AND p.Held);
IF NOT active THEN
    reversing := FALSE;
    IF NOT p.JamTrip THEN
        p.Retries := 0;
    END_IF;
END_IF;
(* one direction at a time, and only DeadTime after the other went off *)
p.RunCmd := active AND NOT reversing AND NOT revWas.Q;
p.RevCmd := active AND reversing AND NOT fwdWas.Q;

IF p.Running THEN
    p.SpeedPct := 100.0;
ELSE
    p.SpeedPct := 0.0;
END_IF;
END_FUNCTION_BLOCK
