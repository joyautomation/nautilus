package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// Logix's MOVE takes no BOOL (RxCMP_E_AUDIT_INVALIDOPTYPE at build). An
// assignment of TRUE or FALSE to a BOOL is a latch or an unlatch: both leave
// the target alone while the rung is false, as the assignment does, where an
// OTE would clear it. That holds for a plain BOOL, a bit of a word, a member
// of a structure, an element of a BOOL array and an Add-On Instruction's
// parameter alike.
const latchType = `TYPE Cell : STRUCT Flag : BOOL; Bits : ARRAY [0..31] OF BOOL; N : DINT; END_STRUCT END_TYPE`

const latchLib = `FUNCTION_BLOCK Latch
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Done : BOOL; N : DINT; END_VAR
VAR_IN_OUT b : Cell; END_VAR
LD
  RUNG a Go { Done := TRUE; b.Flag := TRUE; N := 1 }
  RUNG c /Go { Done := FALSE; b.Flag := FALSE }
END_LD
END_FUNCTION_BLOCK
`

func latchWrite(t *testing.T, rung string) ([]byte, []string, []Diag) {
	t.Helper()
	src := "PROGRAM P\nVAR_EXTERNAL A : BOOL; F : BOOL; K : BOOL; W : DINT; B : Cell; Bs : ARRAY [0..1] OF Cell; Fs : ARRAY [0..31] OF BOOL; I : DINT; END_VAR\nVAR q : Latch; t : TON; c : CTU; ts : ARRAY [0..2] OF TON; END_VAR\nLD\n  RUNG r\n    " + rung + "\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := WriteProgram("p.ld", src, Options{Controller: "T", Libs: []string{latchType, latchLib}, ExportDate: "(pinned)"})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) > 0 {
		return nil, nil, diags
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	return out, rungTexts(f.Controller.Programs[0].Routines[0]), nil
}

func TestBoolAssignmentIsALatchOrUnlatch(t *testing.T) {
	for _, c := range []struct{ name, rung, want string }{
		{"plain true", "A { F := TRUE }", "XIC(A)OTL(F);"},
		{"plain false", "A { F := FALSE }", "XIC(A)OTU(F);"},
		{"bit of a word", "A { W.3 := TRUE }", "XIC(A)OTL(W.3);"},
		{"structure member", "A { B.Flag := TRUE }", "XIC(A)OTL(B.Flag);"},
		{"structure member false", "A { B.Flag := FALSE }", "XIC(A)OTU(B.Flag);"},
		{"member of an element", "A { Bs[1].Flag := TRUE }", "XIC(A)OTL(Bs[1].Flag);"},
		{"element of a member array", "A { B.Bits[2] := FALSE }", "XIC(A)OTU(B.Bits[2]);"},
		{"element of a BOOL array", "A { Fs[3] := TRUE }", "XIC(A)OTL(Fs[3]);"},
		{"instance input", "A { q.Go := TRUE }", "XIC(A)OTL(q.Go);"},
		{"instance output", "A { q.Done := FALSE }", "XIC(A)OTU(q.Done);"},
		{"beside a data instruction", "A { B.Flag := TRUE; B.N := 1 }", "XIC(A)OTL(B.Flag)MOVE(1,B.N);"},
		{"literal in lower case", "A { F := true }", "XIC(A)OTL(F);"},
		{"timer done bit", "A { t.Q := TRUE }", "XIC(A)OTL(t.DN);"},
		{"timer enable bit", "A { t.IN := FALSE }", "XIC(A)OTU(t.EN);"},
		{"counter done bit", "A { c.Q := TRUE }", "XIC(A)OTL(c.DN);"},
		{"counter count-up bit", "A { c.CU := FALSE }", "XIC(A)OTU(c.CU);"},
		{"element of an array of timers", "A { ts[1].Q := TRUE }", "XIC(A)OTL(ts[1].DN);"},
		{"a timer's numeric member keeps its MOVE", "A { t.ET := 5 }", "XIC(A)MOVE(5,t.ACC);"},
		{"a DINT member keeps its MOVE", "A { B.N := 1 }", "XIC(A)MOVE(1,B.N);"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, got, diags := latchWrite(t, c.rung)
			if len(diags) > 0 {
				t.Fatal(diags)
			}
			if len(got) != 1 || got[0] != c.want {
				t.Errorf("rungs %q, want %q", got, c.want)
			}
		})
	}
}

// A BOOL taken from another BOOL, an expression or a number has no instruction
// that holds the target while the rung is false: it is refused by name, with
// its line, where it used to be written as a MOVE the build refuses.
func TestBoolAssignmentWithoutALatchIsRefused(t *testing.T) {
	for _, c := range []struct{ name, rung, target string }{
		{"a BOOL", "A { B.Flag := A }", "B.Flag"},
		{"an expression", "A { B.Flag := A AND F }", "B.Flag"},
		{"a BOOL into an instance input", "A { q.Go := A }", "q.Go"},
		{"a BOOL into a plain BOOL", "A { F := A }", "F"},
		{"a BOOL into a bit", "A { W.3 := A }", "W.3"},
		{"a BOOL into an array element", "A { Fs[I] := A }", "Fs[I]"},
		{"a BOOL into a timer bit", "A { t.Q := A }", "t.Q"},
		{"a number", "A { F := 1 }", "F"},
		{"a typed number", "A { F := BOOL#1 }", "F"},
		{"a whole array", "A { Fs := TRUE }", "Fs"},
		{"a whole array false", "A { Fs := FALSE }", "Fs"},
		{"a whole array member", "A { B.Bits := TRUE }", "B.Bits"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, diags := latchWrite(t, c.rung)
			if len(diags) != 1 || diags[0].Rule != ruleDataOp || diags[0].Line == 0 || !strings.Contains(diags[0].Message, "{ "+c.target+" :=") {
				t.Fatalf("diagnostics %+v", diags)
			}
		})
	}
}

// Inside an Add-On Instruction's logic the same assignments latch and
// unlatch the parameters and the locals, and the program that calls it is
// written as before.
func TestBoolAssignmentInABlockBody(t *testing.T) {
	out, got, diags := latchWrite(t, "q:Latch(Go := F, b := B)")
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	if len(got) == 0 {
		t.Fatal("no rungs")
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	var body []string
	for _, a := range f.Controller.AOIs {
		for _, r := range a.Routines {
			body = append(body, rungTexts(r)...)
		}
	}
	want := []string{"XIC(Go)OTL(Done)OTL(b.Flag)MOVE(1,N);", "XIO(Go)OTU(Done)OTU(b.Flag);"}
	if strings.Join(body, "|") != strings.Join(want, "|") {
		t.Errorf("block rungs %q, want %q", body, want)
	}
}

// The latch is a coil in the middle of the rung, so the checks a mid-rung
// coil has apply to it: ahead of an Add-On Instruction call it is refused,
// and a helper rung that names its tag (a counter's reset) cannot run in the
// rung's order. A reset on another tag is written.
func TestBoolLatchIsCheckedAsAMidRungCoil(t *testing.T) {
	for _, c := range []struct{ name, rung, want string }{
		{"ahead of a block call", "A { F := TRUE } q:Latch(Go := K, b := B)", "coil mid-rung ahead of"},
		{"an unlatch ahead of a block call", "A { F := FALSE } q:Latch(Go := K, b := B)", "coil mid-rung ahead of"},
		{"a counter reset on its tag", "A c:CTU(PV := 2, R := F) { F := TRUE }", "helper rung"},
		{"an unlatch of a counter reset's tag", "A c:CTU(PV := 2, R := F) { F := FALSE }", "helper rung"},
		{"a counter reset on another tag", "A c:CTU(PV := 2, R := K) { F := TRUE }", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, got, diags := latchWrite(t, c.rung)
			if c.want == "" {
				if len(diags) > 0 || len(got) != 3 || !strings.Contains(got[1], "OTL(F)") {
					t.Errorf("rungs %q, diagnostics %+v", got, diags)
				}
				return
			}
			if len(diags) == 0 || diags[0].Rule != ruleCoilPosition || !strings.Contains(diags[0].Message, c.want) {
				t.Errorf("diagnostics %+v, want %q", diags, c.want)
			}
		})
	}
}

// In a block's logic, a BOOL array parameter set to a constant is refused as
// a whole array is anywhere, and a local timer's bits are set as the coil sets
// them.
func TestBoolAssignmentInABlockBodyArraysAndTimers(t *testing.T) {
	lib := `FUNCTION_BLOCK Hold
VAR_INPUT Go : BOOL; END_VAR
VAR_IN_OUT Bits : ARRAY [0..31] OF BOOL; END_VAR
VAR_OUTPUT Done : BOOL; END_VAR
VAR t : TON; END_VAR
LD
  RUNG a Go { t.Q := TRUE; Bits[2] := TRUE }
END_LD
END_FUNCTION_BLOCK
`
	const prog = "PROGRAM P\nVAR_EXTERNAL K : BOOL; Fs : ARRAY [0..31] OF BOOL; END_VAR\nVAR h : Hold; END_VAR\nLD\n  RUNG r h:Hold(Go := K, Bits := Fs)\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := WriteProgram("p.ld", prog, Options{Controller: "T", Libs: []string{lib}, ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	var body []string
	for _, a := range f.Controller.AOIs {
		for _, r := range a.Routines {
			body = append(body, rungTexts(r)...)
		}
	}
	if want := "XIC(Go)OTL(t.DN)OTL(Bits[2]);"; len(body) != 1 || body[0] != want {
		t.Errorf("block rungs %q, want %q", body, want)
	}
	whole := strings.Replace(lib, "{ t.Q := TRUE; Bits[2] := TRUE }", "{ Bits := TRUE }", 1)
	_, diags, err = WriteProgram("p.ld", prog, Options{Controller: "T", Libs: []string{whole}, ExportDate: "(pinned)"})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || diags[0].Rule != ruleDataOp || !strings.Contains(diags[0].Message, "{ Bits := TRUE }") {
		t.Errorf("diagnostics %+v", diags)
	}
}
