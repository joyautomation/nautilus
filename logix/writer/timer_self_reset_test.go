package writer

import (
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/dialect"
)

// @logix reset: after on a timer puts the RES of its own done bit right
// after the TON's rung; it holds only while the timer's own done bit is the
// reset and no rung but the TON's own, after the call, reads the timer.
func TestResetAfterWritesTheResetRightAfterTheTON(t *testing.T) {
	libs, err := dialect.Sources("logix")
	if err != nil {
		t.Fatal(err)
	}
	var ls []string
	for _, l := range libs {
		ls = append(ls, l.ST)
	}
	prog := func(mark, rungs string) string {
		return "PROGRAM P\nVAR a, y, b, w : BOOL; n : DINT;\n t : TONR; " + mark + "\nu : CTU;\nEND_VAR\nLD\n" + rungs + "END_LD\nEND_PROGRAM\n"
	}
	const after = "(* @logix reset: after *)"
	call := "  RUNG r0\n    a t:TONR(PT := T#1S, Reset := t.Q) ( y )\n"
	for _, c := range []struct {
		name, src string
		want      []string // the rungs written; nil: refused with why
		why       string
	}{
		{"marked", prog(after, call), []string{"XIC(a)TON(t,?,?)XIC(t.DN)OTE(y);", "XIC(t.DN)RES(t);"}, ""},
		{"not marked: ahead, as before", prog("", call), []string{"XIC(t.DN)RES(t);", "XIC(a)TON(t,?,?)XIC(t.DN)OTE(y);"}, ""},
		{"a rung after it", prog(after, call+"  RUNG r1\n    b ( w )\n"), []string{"XIC(a)TON(t,?,?)XIC(t.DN)OTE(y);", "XIC(t.DN)RES(t);", "XIC(b)OTE(w);"}, ""},
		{"another bit resets it", prog(after, "  RUNG r0\n    a t:TONR(PT := T#1S, Reset := b) ( y )\n"), nil, "resets a timer by its own done bit"},
		{"the done bit and another", prog(after, "  RUNG r0\n    a t:TONR(PT := T#1S, Reset := AND(t.Q, b)) ( y )\n"), nil, "resets a timer by its own done bit"},
		{"a reader after the TON's rung", prog(after, call+"  RUNG r1\n    t.Q ( w )\n"), nil, "r1 reads it outside the TON's own rung"},
		{"a reader ahead of the TON", prog(after, "  RUNG r1\n    t.Q ( w )\n"+call), nil, "r1 reads it outside the TON's own rung"},
		{"a reader ahead of it on its rung", prog(after, "  RUNG r0\n    /t.Q a t:TONR(PT := T#1S, Reset := t.Q) ( y )\n"), nil, "r0 reads it outside the TON's own rung"},
		{"a bit write of its done bit after the call", prog(after, "  RUNG r0\n    a t:TONR(PT := T#1S, Reset := t.Q) b ( R t.Q )\n"), nil, "writes the timer after its TON"},
		{"a box write of its time after the call", prog(after, "  RUNG r0\n    a t:TONR(PT := T#1S, Reset := t.Q) { t.ET := T#0S }\n"), nil, "writes the timer after its TON"},
		{"called on two rungs", prog(after, call+"  RUNG r1\n    b t:TONR(PT := T#1S, Reset := t.Q) ( w )\n"), nil, "calls the timer too"},
		{"on an array", strings.Replace(prog("", call), "u : CTU;", "u : CTU;\n ts : ARRAY[0..1] OF TONR; "+after, 1), nil, "not an array"},
		{"RES on a timer", strings.Replace(prog("", call), "t : TONR;", "t : TONR; (* @logix reset: RES *)", 1), nil, "@logix reset: RES is for a CTU"},
		{"on a counter", strings.Replace(prog("", call), "u : CTU;", "u : CTU; "+after, 1), nil, "@logix reset: after is for a TON"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc, diags, err := Write(c.src, Options{Controller: "T", ExportDate: "(pinned)", Libs: ls})
			if c.want == nil {
				if err == nil && len(diags) == 0 || !strings.Contains(strings.Join(diagTexts(diags), "\n")+errText(err), c.why) {
					t.Fatalf("want a refusal with %q, got %v %v", c.why, diags, err)
				}
				return
			}
			if err != nil || len(diags) > 0 {
				t.Fatalf("%v %v", err, diags)
			}
			f := mustWrite(t, c.src, Options{Controller: "T", ExportDate: "(pinned)", Libs: ls})
			got := rungTexts(f.Controller.Programs[0].Routines[0])
			if !slices.Equal(got, c.want) {
				t.Errorf("rungs\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
			}
			if _, problems, err := RoundTrip(c.src, Options{Controller: "T", ExportDate: "(pinned)", Libs: ls}); err != nil || len(problems) > 0 {
				t.Errorf("round trip: %v %v\n%s", problems, err, doc)
			}
		})
	}
}

func diagTexts(ds []Diag) (out []string) {
	for _, d := range ds {
		out = append(out, d.Message)
	}
	return out
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// A mark on a timer whose Reset is gone is a warning @allow can silence.
func TestResetAfterWithoutAResetWarns(t *testing.T) {
	src := "PROGRAM P\nVAR a, y : BOOL;\n t : TONR; (* @logix reset: after *)\nEND_VAR\nLD\n  RUNG r0\n    a t:TONR(PT := T#1S) ( y )\nEND_LD\nEND_PROGRAM\n"
	libs, _ := dialect.Sources("logix")
	var ls []string
	for _, l := range libs {
		ls = append(ls, l.ST)
	}
	_, diags, err := Write(src, Options{Controller: "T", ExportDate: "(pinned)", Libs: ls})
	if err != nil || len(diags) != 0 {
		t.Fatalf("a warning is no diag: %v %v", diags, err)
	}
	var warned []string
	_, _, err = Write(src, Options{Controller: "T", ExportDate: "(pinned)", Libs: ls, Warn: func(s string) { warned = append(warned, s) }})
	if err != nil || len(warned) != 1 || !strings.Contains(warned[0], "reset: after, but no rung binds its Reset") {
		t.Errorf("warned %v %v", warned, err)
	}
}

// A mark whose Reset is gone writes no RES: the unused warning says so, and
// a rung that reads the timer is no error (nothing resets it after the TON).
func TestResetAfterWithoutAResetOnlyWarns(t *testing.T) {
	libs, err := dialect.Sources("logix")
	if err != nil {
		t.Fatal(err)
	}
	var ls []string
	for _, l := range libs {
		ls = append(ls, l.ST)
	}
	src := "PROGRAM P\nVAR a, y, w : BOOL;\n t : TONR; (* @logix reset: after *)\nEND_VAR\nLD\n  RUNG r0\n    a t:TONR(PT := T#1S) ( y )\n  RUNG r1\n    t.Q ( w )\nEND_LD\nEND_PROGRAM\n"
	var warns []string
	_, diags, err := Write(src, Options{Controller: "T", ExportDate: "(pinned)", Libs: ls, Warn: func(s string) { warns = append(warns, s) }})
	if err != nil || len(diags) > 0 {
		t.Fatalf("want no error: %v %v", diags, err)
	}
	if !strings.Contains(strings.Join(warns, "\n"), "no rung binds its Reset") {
		t.Errorf("want the unused warning: %v", warns)
	}
}
