PROGRAM Main
FUNCTION_BLOCK Hold
VAR_INPUT Want : LTIME; END_VAR
VAR_OUTPUT Got : LTIME; END_VAR
Got := Want;
END_FUNCTION_BLOCK
VAR_EXTERNAL Long : LTIME; Run : BOOL; END_VAR
VAR
    t1 : TIME := T#20d;
    t2 : TIME := T#10d;
    t3 : TIME;
    l1 : LTIME := LT#30d;
    l2 : LTIME;
    d : DINT;
    li : LINT;
    r : REAL;
    q1, q2, q3, q4, q5, q6 : BOOL;
    dwell : TON;
    h : Hold;
END_VAR
(* TIME arithmetic: LINT milliseconds, saturated into the TIME *)
t3 := t1 + t2;
t3 := t1 - T#5s;
t3 := t1 * t2;
t3 := t1 / t2;
t3 := t1 MOD t2;
t3 := -t1;
t3 := -T#5ms;
(* comparisons: native beside its own type, milliseconds otherwise *)
q1 := t1 + t2 > T#24d;
q2 := t1 > T#30d;
q3 := l1 > T#30d;
q4 := l1 = l2;
q5 := l1 > t1;
q6 := t1 >= t2;
(* LTIME: an LTIME of whole milliseconds *)
l2 := l1 + T#1s;
l2 := t1;
l2 := T#40d;
Long := Long + l1;
t3 := l1;
(* conversions *)
d := TIME_TO_DINT(t1 + t2);
d := LTIME_TO_DINT(l1);
li := LTIME_TO_LINT(l1);
l2 := DINT_TO_LTIME(d);
l2 := LINT_TO_LTIME(li);
l2 := TIME_TO_LTIME(t1);
t3 := LTIME_TO_TIME(l1);
r := LTIME_TO_REAL(l1);
l2 := REAL_TO_LTIME(r);
t3 := TO_TIME(d + 1);
q1 := LTIME_TO_BOOL(l1);
(* a duration with a REAL *)
r := t1 * r;
r := r / t2;
(* a timer's PT, an FB's LTIME pins, MAX mixing TIME and LTIME *)
dwell(IN := Run, PT := l1);
dwell(IN := Run, PT := t1 + t2);
h(Want := t1, Got => t3);
t3 := MAX(t1, l1);
(* MUX mixing TIME and LTIME; 64-bit milliseconds into a TIME; an LTIME product *)
t3 := MUX(1, t1, l1);
l2 := MUX(1, t1, l1);
t3 := LINT_TO_TIME(li);
dwell(IN := Run, PT := li);
l2 := l1 * l2;
t3 := REAL_TO_TIME(r);
END_PROGRAM
