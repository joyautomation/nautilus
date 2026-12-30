(* naut equipment template: PeristalticPump. A copy that is now the project's
   own: change what your pumps need. A peristaltic (tube) pump on a
   variable-speed drive. General engineering practice, not taken from a
   datasheet: check it against your pump's. *)

TYPE
  PeristalticPump : STRUCT
    Auto         : BOOL; (* TRUE: AutoRun decides; FALSE: Start and Stop *)
    AutoRun      : BOOL; (* what your logic asks for in auto *)
    Start        : BOOL; (* operator buttons *)
    Stop         : BOOL;
    Reset        : BOOL; (* clears a fail-to-run, and a leak trip once dry *)
    TubeChanged  : BOOL; (* operator button: zeroes the tube's count, only
                   while stopped *)
    SpeedSpPct   : REAL := 100.0; (* speed asked for, 0 to 100 *)
    StartTime    : TIME := T#5s; (* how long it may take to report running;
                   T#0s means T#5s *)
    MaxRpm       : REAL := 100.0; (* pump head speed at 100 %. Set it, and the
                   next two, for each pump with init: on its tag *)
    MlPerRev     : REAL := 10.0;  (* what one turn moves, with this tube *)
    TubeLifeRevs : DINT := 500000; (* turns a tube is good for; 0: not
                   watched *)
    RunCmd       : BOOL; (* to the drive *)
    SpeedCmdPct  : REAL; (* speed reference to the drive; 0 while stopped *)
    Running      : BOOL; (* run feedback from the drive *)
    SpeedPct     : REAL; (* speed feedback from the drive; with none, copy
                   SpeedCmdPct here *)
    FlowLph      : REAL; (* litres an hour, CALCULATED from speed and MlPerRev,
                   not measured: a worn or burst tube makes it wrong *)
    Amps         : REAL; (* motor current from the drive *)
    Tripped      : BOOL; (* drive fault or overload from the field *)
    TubeLeak     : BOOL; (* from the pump head's leak detector *)
    LeakTrip     : BOOL; (* a leak was seen; held until Reset with it dry *)
    TubeDue      : BOOL; (* the tube has done its turns. It does not stop the
                   pump *)
    FailToRun    : BOOL; (* told to run and did not, within StartTime *)
    Fault        : BOOL; (* tripped, leaking, or failed to run *)
  END_STRUCT;
END_TYPE

FUNCTION_BLOCK PeristalticPumpControl
(* Hand or auto, start and stop and fail to run (lib/EquipmentStartStop.st), the
   speed reference, the calculated flow, the leak trip and the tube's turns.
   The count is a tag of its own, {id}_TubeRevs, handed in as RevsWas and
   back as Revs: only it is retained, so a pump comes back stopped. It is
   kept across a restart only where nautilus.yaml has a retain: section. A tube peristaltic pump may run dry, so
   there is no dry-run trip. *)
VAR_IN_OUT
    p : PeristalticPump;
END_VAR
VAR_INPUT
    RevsWas : DINT; (* the retained count as it stands *)
END_VAR
VAR_OUTPUT
    Revs : DINT; (* turns on this tube *)
END_VAR
VAR
    run     : EquipmentStartStop;
    cleared : R_TRIG;
    changed : R_TRIG;
    running : TON;  (* how long this run has gone on *)
    counted : TIME; (* of which this much is in the count *)
    part    : REAL; (* the part of a turn not yet counted *)
END_VAR

cleared(CLK := p.Reset);
IF p.TubeLeak THEN
    p.LeakTrip := TRUE;
ELSIF cleared.Q THEN
    p.LeakTrip := FALSE;
END_IF;

run(Auto := p.Auto, AutoRun := p.AutoRun, Start := p.Start, Stop := p.Stop,
    Reset := p.Reset, Tripped := p.Tripped OR p.LeakTrip, Running := p.Running,
    RunWas := p.RunCmd, FailWas := p.FailToRun, FailTime := p.StartTime);
p.FailToRun := run.FailToRun;
p.Fault := run.Fault;
p.RunCmd := run.Run;

IF p.RunCmd THEN
    p.SpeedCmdPct := p.SpeedSpPct;
ELSE
    p.SpeedCmdPct := 0.0;
END_IF;
IF p.SpeedCmdPct > 100.0 THEN
    p.SpeedCmdPct := 100.0;
ELSIF p.SpeedCmdPct < 0.0 THEN
    p.SpeedCmdPct := 0.0;
END_IF;

IF p.Running THEN
    p.FlowLph := p.SpeedPct / 100.0 * p.MaxRpm * p.MlPerRev * 0.06;
ELSE
    p.FlowLph := 0.0;
END_IF;

(* turns, from the time the pump has really run since the last scan, so a long
   or uneven scan and short runs all count; only the scan it stops in is lost.
   The timer starts again each hour, well before it would stop at PT *)
running(IN := p.Running, PT := T#1h);
IF p.Running THEN
    part := part + p.SpeedPct / 100.0 * p.MaxRpm / 60000.0
        * DINT_TO_REAL(TIME_TO_DINT(running.ET - counted));
    counted := running.ET;
ELSE
    counted := T#0s;
END_IF;
IF running.Q THEN
    running(IN := FALSE, PT := T#1h);
    running(IN := p.Running, PT := T#1h);
    counted := T#0s;
END_IF;
Revs := RevsWas;
WHILE part >= 1.0 DO
    Revs := Revs + 1;
    part := part - 1.0;
END_WHILE;

changed(CLK := p.TubeChanged);
IF changed.Q AND NOT p.RunCmd AND NOT p.Running THEN
    Revs := 0;
    part := 0.0;
END_IF;
p.TubeDue := p.TubeLifeRevs > 0 AND Revs >= p.TubeLifeRevs;
END_FUNCTION_BLOCK
