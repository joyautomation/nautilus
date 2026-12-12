package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

func ssvRoundTrip(t *testing.T, tags []string, rungs []string) (src string, out []byte) {
	t.Helper()
	p := mustImport(t, miniL5X(tags, rungs...))
	for _, nt := range p.Notes {
		if nt.Rung >= 0 {
			t.Fatalf("note: %s", nt)
		}
	}
	src = string(p.Files["Main.ld"])
	out, diags, err := writer.Write(src, writer.Options{Controller: "Mini"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v\n%s", err, diags, src)
	}
	back, _ := l5x.Parse(out)
	if got := rungTexts(back, "Main", "MainRoutine"); strings.Join(got, "\n") != strings.Join(rungs, "\n") {
		t.Errorf("written back:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(rungs, "\n  "))
	}
	return src, out
}

// SSV(WallClockTime,,LocalDateTime,x[k]) is SET_CLOCK, level-enabled by the
// rung and fed from x[k..k+6]; it writes back as the same SSV, with no
// instance tag, in a run that starts inside a longer array and under a
// condition (#1844).
func TestSSVImportsAsSetClockAndRoundTrips(t *testing.T) {
	src, out := ssvRoundTrip(t,
		[]string{"setv:DINT[7]", "big:DINT[12]", "go:BOOL"},
		[]string{
			"SSV(WallClockTime,,LocalDateTime,setv[0]);",
			"XIC(go)SSV(WallClockTime,,LocalDateTime,big[3]);",
		})
	for _, want := range []string{
		"setClock : SET_CLOCK;",
		"setClock:SET_CLOCK(YEAR := setv[0], MONTH := setv[1], DAY := setv[2], HOUR := setv[3], MINUTE := setv[4], SECOND := setv[5], MICROSECOND := setv[6])",
		"MICROSECOND := big[9])",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in\n%s", want, src)
		}
	}
	if strings.Contains(string(out), `Name="setClock"`) {
		t.Errorf("the folded SET_CLOCK should leave no tag")
	}
}

// What has no SSV form stays refused by name, as before, or is refused for
// its operand.
func TestSSVNearMissesStayRefused(t *testing.T) {
	cases := map[string]struct {
		tags []string
		rung string
	}{
		"other class":     {[]string{"v:DINT[7]"}, "SSV(Task,THIS,Watchdog,v[0]);"},
		"other attribute": {[]string{"v:DINT[7]"}, "SSV(WallClockTime,,CSTOffset,v[0]);"},
		"gmt":             {[]string{"v:DINT[7]"}, "SSV(WallClockTime,,GMTOffset,v[0]);"},
		"instance named":  {[]string{"v:DINT[7]"}, "SSV(WallClockTime,x,LocalDateTime,v[0]);"},
		"too short":       {[]string{"v:DINT[6]"}, "SSV(WallClockTime,,LocalDateTime,v[0]);"},
		"run past end":    {[]string{"v:DINT[10]"}, "SSV(WallClockTime,,LocalDateTime,v[4]);"},
		"not dint":        {[]string{"v:INT[7]"}, "SSV(WallClockTime,,LocalDateTime,v[0]);"},
		"scalar":          {[]string{"v:DINT"}, "SSV(WallClockTime,,LocalDateTime,v);"},
	}
	for name, c := range cases {
		p := mustImport(t, miniL5X(c.tags, c.rung))
		refused := false
		for _, nt := range p.Notes {
			refused = refused || nt.Rung >= 0 && nt.Reason == "SSV"
		}
		if !refused {
			t.Errorf("%s: want a refusal of SSV, got %v", name, p.Notes)
		}
	}
}

// The writer folds only what an SSV can say: not SET_CLOCK's ERR output,
// not an input run that is not contiguous.
func TestSetClockWriterRefusals(t *testing.T) {
	head := "PROGRAM Main\nVAR_EXTERNAL\n  x : ARRAY [0..6] OF DINT;\n  y : ARRAY [0..6] OF DINT;\n  bad : BOOL;\nEND_VAR\nVAR\n  sc : SET_CLOCK;\nEND_VAR\nLD\n"
	tail := "END_LD\nEND_PROGRAM\n"
	rung := func(body string) string { return head + "RUNG r0\n" + body + tail }
	good := "YEAR := x[0], MONTH := x[1], DAY := x[2], HOUR := x[3], MINUTE := x[4], SECOND := x[5], MICROSECOND := x[6]"
	cases := map[string]string{
		"ERR bound":   "sc:SET_CLOCK(" + good + ", ERR => bad)\n",
		"ERR read":    "sc:SET_CLOCK(" + good + ")\nRUNG r1\nsc.ERR ( bad )\n",
		"swapped":     "sc:SET_CLOCK(" + strings.Replace(good, "MONTH := x[1], DAY := x[2]", "MONTH := x[2], DAY := x[1]", 1) + ")\n",
		"other array": "sc:SET_CLOCK(" + strings.Replace(good, "SECOND := x[5]", "SECOND := y[5]", 1) + ")\n",
		"gap":         "sc:SET_CLOCK(" + strings.Replace(good, "MICROSECOND := x[6]", "MICROSECOND := x[7]", 1) + ")\n",
		"missing":     "sc:SET_CLOCK(" + strings.Replace(good, ", MICROSECOND := x[6]", "", 1) + ")\n",
		"literal":     "sc:SET_CLOCK(" + strings.Replace(good, "YEAR := x[0]", "YEAR := 2026", 1) + ")\n",
	}
	reasons := map[string]string{
		"ERR bound": "has no error output", "ERR read": "has no error output",
		"swapped": "contiguous run", "other array": "contiguous run", "gap": "contiguous run",
		"missing": "is not bound", "literal": "not an element of an array",
	}
	for name, body := range cases {
		_, diags, err := writer.Write(rung(body), writer.Options{Controller: "Mini"})
		if err == nil && len(diags) == 0 {
			t.Errorf("%s: written without a diagnostic", name)
		}
		if want := reasons[name]; err == nil && !strings.Contains(fmt.Sprint(diags), want) {
			t.Errorf("%s: want a diagnostic naming %q, got %v", name, want, diags)
		}
	}
	// The same program without the near miss writes.
	if _, diags, err := writer.Write(rung("sc:SET_CLOCK("+good+")\n"), writer.Options{Controller: "Mini"}); err != nil || len(diags) > 0 {
		t.Errorf("control: %v %v", err, diags)
	}
}

// A leg that ends the rung and does something is a rung of its own; it used
// to vanish, with no note (#1859). An SSV leg imports and writes back as its
// own SSV rung; an instruction with no form refuses the rung.
func TestLastBranchLegIsNeverDropped(t *testing.T) {
	tags := []string{"v:DINT[7]", "a:BOOL", "b:BOOL", "c:BOOL"}
	for _, r := range []string{
		"XIC(a)[SSV(WallClockTime,,LocalDateTime,v[0]),OTE(b)];",
		"[XIC(a)SSV(WallClockTime,,LocalDateTime,v[0]),XIC(b)OTE(c)];",
	} {
		p := mustImport(t, miniL5X(tags, r))
		if src := string(p.Files["Main.ld"]); !strings.Contains(src, "SET_CLOCK(") {
			t.Errorf("%s: the SSV leg was dropped:\n%s", r, src)
		}
		if len(p.Notes) != 0 {
			t.Errorf("%s: notes %v", r, p.Notes)
		}
	}
	for _, r := range []string{
		"XIC(a)[GSV(WallClockTime,,LocalDateTime,v[0]),OTE(b)];",
		"XIC(a)[FOO(a),OTE(b)];",
	} {
		p := mustImport(t, miniL5X(tags, r))
		if len(p.Notes) == 0 || strings.Contains(string(p.Files["Main.ld"]), "( b )") {
			t.Errorf("%s: want the rung refused, got notes %v\n%s", r, p.Notes, p.Files["Main.ld"])
		}
	}
}

// The fold needs DINT elements, and each pin once.
func TestSetClockWriterNeedsDintAndOnePerPin(t *testing.T) {
	good := "YEAR := x[0], MONTH := x[1], DAY := x[2], HOUR := x[3], MINUTE := x[4], SECOND := x[5], MICROSECOND := x[6]"
	prog := func(typ, call string) string {
		return "PROGRAM Main\nVAR_EXTERNAL\n  x : ARRAY [0..6] OF " + typ + ";\nEND_VAR\nVAR\n  sc : SET_CLOCK;\nEND_VAR\nLD\nRUNG r0\n" + call + "\nEND_LD\nEND_PROGRAM\n"
	}
	for _, typ := range []string{"INT", "REAL", "LINT"} {
		_, diags, err := writer.Write(prog(typ, "sc:SET_CLOCK("+good+")"), writer.Options{Controller: "Mini"})
		if err == nil && !strings.Contains(fmt.Sprint(diags), "seven DINTs") {
			t.Errorf("%s array: want a refusal, got %v", typ, diags)
		}
	}
	_, diags, err := writer.Write(prog("DINT", "sc:SET_CLOCK("+good+", DAY := x[2])"), writer.Options{Controller: "Mini"})
	if err == nil && !strings.Contains(fmt.Sprint(diags), "bound twice") {
		t.Errorf("duplicate pin: got %v", diags)
	}
}

// The fold needs the seven elements to exist: a scalar or a short array is
// refused, not written as an SSV that reads past it.
func TestSetClockWriterNeedsSevenElements(t *testing.T) {
	good := "YEAR := x[1], MONTH := x[2], DAY := x[3], HOUR := x[4], MINUTE := x[5], SECOND := x[6], MICROSECOND := x[7]"
	for _, decl := range []string{"x : DINT;", "x : ARRAY [0..3] OF DINT;", "x : ARRAY [1..8] OF DINT;"} {
		src := "PROGRAM Main\nVAR_EXTERNAL\n  " + decl + "\nEND_VAR\nVAR\n  sc : SET_CLOCK;\nEND_VAR\nLD\nRUNG r0\nsc:SET_CLOCK(" + good + ")\nEND_LD\nEND_PROGRAM\n"
		_, diags, err := writer.Write(src, writer.Options{Controller: "Mini"})
		if err == nil && !strings.Contains(fmt.Sprint(diags), "is not inside") && !strings.Contains(fmt.Sprint(diags), "seven DINTs") {
			t.Errorf("%s: want a refusal, got %v", decl, diags)
		}
	}
}

// An OSR or OSF in a last-branch leg writes its output bit, so the leg is
// imported (or refuses the rung), not dropped.
func TestLastBranchOneShotLegKeepsItsOutput(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"a:BOOL", "b:BOOL", "c:BOOL", "s:BOOL", "d:BOOL"}, "XIC(a)[XIC(c)OSR(s,d),OTE(b)];"))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "( P d )") || !strings.Contains(src, "( b )") {
		t.Errorf("the OSR leg's output d was dropped:\n%s", src)
	}
}
