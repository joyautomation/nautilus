package main

import (
	"strings"
	"testing"
)

// A TIME given a bare number under a second in init: is warned of (ten
// milliseconds where ten seconds were meant); a unit or a long one is not.
func TestCheckBareNumberTimeInit(t *testing.T) {
	files := func(tags string) map[string]string {
		return map[string]string{
			"nautilus.yaml": "tasks:\n  - program: program.st\ntags:\n" + tags,
			"types.st":      `TYPE V : STRUCT Travel : TIME; Steps : ARRAY[1..3] OF TIME; END_STRUCT END_TYPE`,
			"program.st":    "PROGRAM Main\nVAR x : TIME; END_VAR\nx := V1.Travel + Delay;\nEND_PROGRAM\n",
		}
	}
	const delay = `  - { name: Delay, role: setpoint, type: TIME, init: 5000 }
`
	out, code := checkIn(t, files(delay+"  - { name: V1, role: setpoint, type: V, init: { travel: 10, Steps: [T#1s, 500, 90000] } }\n"))
	for _, want := range []string{
		"init: V1.Travel is 10, which is 10 ms; write 10s or T#10s for seconds, or 10ms if milliseconds are meant",
		"init: V1.Steps[2] is 500, which is 500 ms",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if code != 0 || strings.Count(out, "init: ") != 2 {
		t.Errorf("exit %d, want two warnings and no error:\n%s", code, out)
	}

	quiet := []string{
		// a unit, milliseconds meant, zero, and a long number
		"  - { name: V1, role: setpoint, type: V, init: { Travel: T#10s, Steps: [10ms, 0, 1000] } }\n",
		"  # (* @allow tags/time-bare-number: a 10 ms pulse *)\n  - { name: V1, role: setpoint, type: V, init: { Travel: 10 } }\n",
	}
	for _, tags := range quiet {
		if out, code := checkIn(t, files(delay+tags)); code != 0 || strings.Contains(out, "milliseconds are meant") {
			t.Errorf("exit %d, want no warning for\n%s\n%s", code, tags, out)
		}
	}
	m := files(delay + "  - { name: V1, role: setpoint, type: V, init: { Travel: 10 } }\n")
	m["nautilus.yaml"] += "check: { disable: [tags/time-bare-number] }\n"
	if out, _ := checkIn(t, m); strings.Contains(out, "milliseconds are meant") {
		t.Errorf("check: disable: did not switch it off:\n%s", out)
	}
	// a scalar TIME tag too
	out, _ = checkIn(t, files("  - { name: Delay, role: setpoint, type: TIME, init: 30 }\n  - { name: V1, role: setpoint, type: V }\n"))
	if !strings.Contains(out, "init: Delay is 30, which is 30 ms") {
		t.Errorf("no warning for a TIME tag:\n%s", out)
	}
	// a tag with a range takes no unit, so the advice is a number
	out, _ = checkIn(t, files(delay+"  - { name: Dwell, role: setpoint, type: TIME, init: 500, min: 100, max: 900000 }\n  - { name: V1, role: setpoint, type: V }\n"))
	if !strings.Contains(out, "a tag with min/max takes a number: write 500000 for seconds") {
		t.Errorf("wrong advice for a ranged TIME:\n%s", out)
	}
	// your own block's inputs, not a built-in's PT
	m = files(delay + "  - { name: V1, role: setpoint, type: V }\n  - { name: W, role: state, type: Waiter, init: { wait: 10 } }\n  - { name: Tmr, role: state, type: TON, init: { PT: 10 } }\n")
	m["program.st"] = "PROGRAM Main\nVAR x : TIME; b : BOOL; END_VAR\nx := V1.Travel + Delay;\nb := W.Done OR Tmr.Q;\nEND_PROGRAM\n"
	m["types.st"] += "\nFUNCTION_BLOCK Waiter VAR_INPUT Wait : TIME; END_VAR VAR_OUTPUT Done : BOOL; END_VAR Done := Wait > T#0s; END_FUNCTION_BLOCK\n"
	out, code = checkIn(t, m)
	if code != 0 || !strings.Contains(out, "init: W.Wait is 10, which is 10 ms") || strings.Contains(out, "init: Tmr") {
		t.Errorf("exit %d, want W.Wait warned and Tmr not:\n%s", code, out)
	}
}
