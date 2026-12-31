FUNCTION_BLOCK NT_PID
(* nautilus's PID for Logix (pid.go). *)
VAR_INPUT
    AUTO : BOOL;
    PV : REAL;
    SP : REAL;
    KP : REAL;
    KI : REAL;
    KD : REAL;
    CV_MAN : REAL;
    CV_MIN : REAL;
    CV_MAX : REAL;
    DIRECT : BOOL;
    DT : REAL;
    DB : REAL;
    RESET : BOOL;
END_VAR
VAR_OUTPUT
    CV : REAL;
    ERR : REAL;
    SAT_HI : BOOL;
    SAT_LO : BOOL;
    P_TERM : REAL;
    I_TERM : REAL;
    D_TERM : REAL;
END_VAR
VAR
    clk : TON;
    lastMs : DINT;
    called : BOOL;
    integral : REAL;
    prevPV : REAL;
    dFilt : REAL;
    havePrev : BOOL;
    prevAuto : BOOL;
    nowMs : DINT;
    sinceMs : DINT;
    loLim : REAL;
    hiLim : REAL;
    swap : REAL;
    meas : REAL;
    step : REAL;
    errRaw : REAL;
    errPID : REAL;
    errAbs : REAL;
    pOut : REAL;
    rawDeriv : REAL;
    alpha : REAL;
    deriv : REAL;
    dOut : REAL;
    candidate : REAL;
    unclamped : REAL;
    before : REAL;
    target : REAL;
    limHi : BOOL;
    limLo : BOOL;
    out : REAL;
    clk2 : TON;
    useClk2 : BOOL;
    handOver : BOOL;
    handed : BOOL;
END_VAR

(* naut-pid-twin: nautilus's PID, written by naut. *)
(* A restart starts the PID over, as nautilus does. *)
IF FIRST_SCAN() THEN
    called := FALSE;
    havePrev := FALSE;
    prevAuto := FALSE;
    integral := 0.0;
    prevPV := 0.0;
    dFilt := 0.0;
END_IF;

(* CV_MIN and CV_MAX both 0 (unbound): the IEC 0..100 range. *)
loLim := CV_MIN;
hiLim := CV_MAX;
IF loLim = 0.0 AND hiLim = 0.0 THEN
    hiLim := 100.0;
END_IF;
IF loLim > hiLim THEN
    swap := loLim;
    loLim := hiLim;
    hiLim := swap;
END_IF;

(* The time since this instance's last call, from a timer of its own. Before
   a DINT of milliseconds runs out, the other timer takes over: it starts on
   the call that last reads this one, and the next call measures from what it
   read on that one, so no interval is lost. One call of each timer: Logix
   Designer warns about a second one. Never two handovers in a row, so the
   timer left behind is always reset. *)
handOver := lastMs > 500000000 AND NOT handed;
handed := handOver;
clk(IN := NOT useClk2 OR handOver, PT := T#20d);
clk2(IN := useClk2 OR handOver, PT := T#20d);
IF useClk2 THEN
    nowMs := TIME_TO_DINT(clk2.ET);
ELSE
    nowMs := TIME_TO_DINT(clk.ET);
END_IF;
meas := 0.0;
IF called AND nowMs > lastMs THEN
    sinceMs := nowMs - lastMs;
    meas := DINT_TO_REAL(sinceMs) / 1000.0;
END_IF;
called := TRUE;
lastMs := nowMs;
IF handOver THEN
    useClk2 := NOT useClk2;
    IF useClk2 THEN
        lastMs := TIME_TO_DINT(clk2.ET);
    ELSE
        lastMs := TIME_TO_DINT(clk.ET);
    END_IF;
END_IF;
IF DT > 0.0 THEN
    step := DT;
ELSE
    step := meas;
END_IF;

(* Error and deadband. *)
IF DIRECT THEN
    errRaw := PV - SP;
ELSE
    errRaw := SP - PV;
END_IF;
errPID := errRaw;
errAbs := ABS(errRaw);
IF DB > 0.0 AND errAbs <= DB THEN
    errPID := 0.0;
END_IF;
pOut := KP * errPID;

(* Derivative on PV, first-order filtered (N = 10). *)
rawDeriv := 0.0;
IF havePrev AND step > 0.0 THEN
    rawDeriv := (PV - prevPV) / step;
END_IF;
IF KD > 0.0 AND step > 0.0 THEN
    alpha := step / (KD / 10.0 + step);
    dFilt := dFilt + alpha * (rawDeriv - dFilt);
ELSE
    dFilt := rawDeriv;
END_IF;
prevPV := PV;
deriv := dFilt;
IF NOT DIRECT THEN
    deriv := -dFilt;
END_IF;
dOut := KP * KD * deriv;

(* Integral: MANUAL, and the first call in AUTO too, back-solves it so that
   P+I+D equals CV_MAN, or the limit CV_MAN is past. AUTO then integrates,
   except on the first call after MANUAL and while the output is past a
   limit the error pushes towards; a step that would cross stops on it. *)
limHi := FALSE;
limLo := FALSE;
IF NOT AUTO OR NOT havePrev THEN
    IF KP <> 0.0 AND KI <> 0.0 THEN
        target := CV_MAN;
        IF target > hiLim THEN
            target := hiLim;
            limHi := TRUE;
        ELSIF target < loLim THEN
            target := loLim;
            limLo := TRUE;
        END_IF;
        integral := (target - pOut - dOut) / (KP * KI);
    ELSE
        integral := 0.0;
    END_IF;
ELSIF KI <> 0.0 AND step > 0.0 AND prevAuto THEN
    candidate := integral + errPID * step;
    unclamped := pOut + KP * KI * candidate + dOut;
    before := pOut + KP * KI * integral + dOut;
    IF unclamped > hiLim AND errPID > 0.0 THEN
        IF before < hiLim THEN
            integral := (hiLim - pOut - dOut) / (KP * KI);
        END_IF;
        limHi := TRUE;
    ELSIF unclamped < loLim AND errPID < 0.0 THEN
        IF before > loLim THEN
            integral := (loLim - pOut - dOut) / (KP * KI);
        END_IF;
        limLo := TRUE;
    ELSE
        integral := candidate;
    END_IF;
END_IF;
IF RESET THEN
    integral := 0.0;
    limHi := FALSE;
    limLo := FALSE;
END_IF;
prevAuto := AUTO;
havePrev := TRUE;

I_TERM := KP * KI * integral;
IF AUTO THEN
    out := pOut + I_TERM + dOut;
ELSE
    out := CV_MAN;
END_IF;
SAT_HI := FALSE;
SAT_LO := FALSE;
IF out > hiLim OR limHi THEN
    out := hiLim;
    SAT_HI := TRUE;
ELSIF out < loLim OR limLo THEN
    out := loLim;
    SAT_LO := TRUE;
END_IF;
CV := out;
ERR := errRaw;
P_TERM := pOut;
D_TERM := dOut;
END_FUNCTION_BLOCK
