package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ld"
)

// A rung kept as Logix text is refused until the writer sends that text
// back: never written as the NOP() an empty rung is. The rungs around it
// are checked as ever.
func TestVerbatimRungRefusedNotWrittenAsNOP(t *testing.T) {
	keep := ld.Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Reason: "COP reads past its source"}
	src := "PROGRAM P\nVAR_EXTERNAL A : BOOL; B : BOOL; Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR\nLD\n" +
		"  RUNG r0 A ( B )\n  RUNG keep (* " + keep.Pragma() + " *)\n  RUNG r2 B ( A )\nEND_LD\nEND_PROGRAM\n"
	if ruleVerbatimRung != ld.VerbatimRule {
		t.Fatalf("the writer's rule %s is not lang/ld's %s, whose @allow switches LD001 off", ruleVerbatimRung, ld.VerbatimRule)
	}
	diags, err := Check(src)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !hasDiag(diags, ruleVerbatimRung, "rung keep is kept as Logix text (@logix verbatim: COP reads past its source)") {
		t.Fatalf("no %s refusal:\n%s", ruleVerbatimRung, joinDiags(diags))
	}
	for _, d := range diags {
		if d.Rule == ruleVerbatimRung && d.Line != 5 {
			t.Errorf("refusal on line %d, want the rung's line 5", d.Line)
		}
	}
	if len(diags) != 1 {
		t.Errorf("want only the verbatim refusal:\n%s", joinDiags(diags))
	}
	plain := strings.Replace(src, "  RUNG keep (* "+keep.Pragma()+" *)\n", "  RUNG keep\n", 1)
	if diags, err := Check(plain); err != nil || len(diags) != 0 {
		t.Errorf("the same routine with an empty rung there: %v\n%s", err, joinDiags(diags))
	}
}

// Every way out of the writer refuses the rung, not only Write: logix
// serve and deploy's sessions write through these alone.
func TestVerbatimRungRefusedByEveryEntryPoint(t *testing.T) {
	keep := ld.Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Reason: "COP reads past its source"}
	src := "PROGRAM P\nVAR_EXTERNAL A : BOOL; B : BOOL; Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR\nLD\n" +
		"  RUNG r0 A ( B )\n  RUNG keep (* " + keep.Pragma() + " *)\nEND_LD\nEND_PROGRAM\n"
	opts := func() Options { return Options{Controller: "C"} }
	refused := func(name string, out []byte, diags []Diag, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			return
		}
		if out != nil || !hasDiag(diags, ruleVerbatimRung, "rung keep is kept as Logix text") {
			t.Errorf("%s wrote it: %d bytes\n%s", name, len(out), joinDiags(diags))
		}
	}
	out, diags, err := WriteRungs(src, opts())
	refused("WriteRungs", out, diags, err)
	out, diags, err = WriteRoutine("P.ld", src, opts())
	refused("WriteRoutine", out, diags, err)
	out, diags, err = WriteProgramPartial("P.ld", src, opts())
	refused("WriteProgramPartial", out, diags, err)
	out, diags, err = WriteSkeleton("P.ld", src, opts())
	refused("WriteSkeleton", out, diags, err)
	if vals, err := CodeValues("P.ld", src, opts()); err == nil || vals != nil {
		t.Errorf("CodeValues: %v %v, want it refused", vals, err)
	}
	// A tab between the words is the pragma; a near miss is no comment on
	// an empty rung: neither is ever written as NOP().
	tab := strings.Replace(src, "@logix verbatim", "@logix\tverbatim", 1)
	out, diags, err = Write(tab, opts())
	refused("Write, a tab", out, diags, err)
	near := strings.Replace(src, "@logix verbatim", "@logix-verbatim", 1)
	if out, _, err := Write(near, opts()); err == nil || out != nil || !strings.Contains(err.Error(), "reads like a verbatim pragma but is not one") {
		t.Errorf("Write, a near miss: %v (%d bytes), want it refused", err, len(out))
	}
}

// The manifest tags a verbatim rung's operands name are among the tags the
// program names without declaring them: the lowering lets the rung through
// to find them, so the refusal is the only diagnostic, not "the program
// does not compile".
func TestVerbatimRungOperandsAreImplicitTags(t *testing.T) {
	keep := ld.Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Reason: "kept"}
	src := "PROGRAM P\nLD\n  RUNG r0 A ( B )\n  RUNG keep (* " + keep.Pragma() + " *)\nEND_LD\nEND_PROGRAM\n"
	_, diags, err := Write(src, Options{Controller: "C", Tags: map[string]string{"A": "BOOL", "B": "BOOL", "Src": "ARRAY[0..9] OF DINT", "Dst": "ARRAY[0..9] OF DINT"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || diags[0].Rule != ruleVerbatimRung {
		t.Errorf("want only the verbatim refusal:\n%s", joinDiags(diags))
	}
}

// A verbatim rung in a block's logic (an Add-On Instruction's routine, where
// the import keeps the COP it cannot carry) is refused the same way.
func TestVerbatimRungInAOILogicRefused(t *testing.T) {
	keep := ld.Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Reason: "COP reads past its source"}
	src := "FUNCTION_BLOCK Blk\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Done : BOOL; END_VAR\nVAR Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR\nLD\n" +
		"  RUNG r0 Go ( Done )\n  RUNG keep (* " + keep.Pragma() + " *)\nEND_LD\nEND_FUNCTION_BLOCK\n" +
		"PROGRAM P\nVAR_EXTERNAL A : BOOL; B : BOOL; END_VAR\nVAR b : Blk; END_VAR\nLD\n  RUNG r0 A b:Blk(Go := A) ( B )\nEND_LD\nEND_PROGRAM\n"
	diags, err := Check(src)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !hasDiag(diags, ruleVerbatimRung, "rung keep is kept as Logix text") {
		t.Fatalf("no %s refusal in the block's logic:\n%s", ruleVerbatimRung, joinDiags(diags))
	}
}

// An @allow logix/verbatim-rung switches off the LD001 findings a verbatim
// rung causes, so the writer does not call it a pragma that switches
// nothing off; an @allow of another of its error rules still is.
func TestAllowVerbatimRungIsNotANoOp(t *testing.T) {
	src := "PROGRAM P\n(* @allow logix/verbatim-rung: the COP rung waits on its mapping *)\n(* @allow logix/coil-position: no reason to *)\nVAR_EXTERNAL A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG r0 A ( B )\nEND_LD\nEND_PROGRAM\n"
	_, warnings, err := CheckProgramWarnings("P.ld", src)
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, w := range warnings {
		notes = append(notes, w.Message)
	}
	all := strings.Join(notes, "\n")
	if strings.Contains(all, "logix/verbatim-rung") {
		t.Errorf("@allow logix/verbatim-rung noted as a no-op:\n%s", all)
	}
	if !strings.Contains(all, "@allow logix/coil-position") {
		t.Errorf("the other error rule's @allow is not noted (the test is not seeing notes):\n%s", all)
	}
}
