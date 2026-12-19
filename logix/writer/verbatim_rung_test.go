package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
)

const verbatimDecls = "VAR_EXTERNAL A : BOOL; B : BOOL; Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR\n"

func verbatimProgram(keep ld.Verbatim, header string) string {
	return "PROGRAM P\n" + header + verbatimDecls + "LD\n" +
		"  RUNG r0 A ( B )\n  RUNG keep (* " + keep.Pragma() + " *)\n  RUNG r2 B ( A )\nEND_LD\nEND_PROGRAM\n"
}

func writtenRungs(t *testing.T, raw []byte, program string) []l5x.Rung {
	t.Helper()
	f, err := l5x.Parse(raw)
	if err != nil {
		t.Fatalf("the written document does not parse: %v", err)
	}
	for _, p := range f.Controller.Programs {
		if p.Name == program {
			for _, r := range p.Routines {
				return r.Rungs
			}
		}
	}
	t.Fatalf("no program %s in:\n%s", program, raw)
	return nil
}

// A rung kept as Logix text goes back as that text, byte for byte, in its
// place among the rungs around it, with its own comment; never as the
// NOP() an empty rung is. The write warns, once, that nautilus does not
// run or simulate it.
func TestVerbatimRungWrittenBackUnchanged(t *testing.T) {
	keep := ld.Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Comment: "copy the recipe\nall of it", Reason: "COP reads past its source"}
	if ruleVerbatimRung != ld.VerbatimRule {
		t.Fatalf("the writer's rule %s is not lang/ld's %s, whose @allow switches LD001 off", ruleVerbatimRung, ld.VerbatimRule)
	}
	var warned []string
	raw, diags, err := Write(verbatimProgram(keep, ""), Options{Controller: "C", Warn: func(s string) { warned = append(warned, s) }})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v\n%s", err, joinDiags(diags))
	}
	rungs := writtenRungs(t, raw, "P")
	if len(rungs) != 3 || strings.TrimSpace(rungs[1].Text) != "COP(Src[0],Dst[0],10);" || rungs[1].Comment != "copy the recipe\nall of it" {
		t.Fatalf("rungs %+v, want the kept text second, with its comment", rungs)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "rung keep is kept as Logix text (@logix verbatim: COP reads past its source)") ||
		!strings.Contains(warned[0], "nautilus does not run or simulate it") || !strings.HasSuffix(warned[0], "["+ruleVerbatimRung+"]") {
		t.Errorf("warnings %q, want one %s naming the rung", warned, ruleVerbatimRung)
	}
	_, warnings, err := CheckProgramWarnings("P.ld", verbatimProgram(keep, ""), nil)
	if err != nil || len(warnings) != 1 || warnings[0].Rule != ruleVerbatimRung || warnings[0].Line != 5 {
		t.Errorf("check warnings %v %+v, want one %s on the rung's line 5", err, warnings, ruleVerbatimRung)
	}
}

// The warning is one a POU's @allow (with its reason) or check.disable
// switches off; nothing else changes.
func TestVerbatimRungWarningSilenceable(t *testing.T) {
	keep := ld.Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Reason: "kept"}
	if w, known := IsWarningRule(ruleVerbatimRung); !w || !known {
		t.Fatalf("%s is not a warning rule", ruleVerbatimRung)
	}
	src := verbatimProgram(keep, "(* @allow logix/verbatim-rung: the COP is measured on the bench *)\n")
	_, warnings, err := CheckProgramWarnings("P.ld", src, nil)
	if err != nil || len(warnings) != 0 {
		t.Errorf("with @allow: %v %+v", err, warnings)
	}
	var warned []string
	if _, diags, err := Write(verbatimProgram(keep, ""), Options{Controller: "C", Quiet: map[string]bool{ruleVerbatimRung: true}, Warn: func(s string) { warned = append(warned, s) }}); err != nil || len(diags) > 0 || len(warned) != 0 {
		t.Errorf("quieted: %v %s %q", err, joinDiags(diags), warned)
	}
}

// The tags the text names must be the pragma's operands, each declared,
// and no rack point: a hand edit of either side, or a rename of a variable
// the text names, is an error no pragma switches off, never wrong text.
func TestVerbatimRungOperandsMustMatchItsText(t *testing.T) {
	cases := []struct {
		name string
		keep ld.Verbatim
		want string
	}{
		{"an operand the text lacks", ld.Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst", "A"}}, "names 'Src, Dst', and its operands are 'Src, Dst, A'"},
		{"a name the operands lack", ld.Verbatim{Text: "XIC(A)COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}}, "names 'A, Src, Dst', and its operands are 'Src, Dst'"},
		{"a renamed variable", ld.Verbatim{Text: "COP(Source[0],Dst[0],10);", Operands: []string{"Source", "Dst"}}, "names Source, which is not a declared variable"},
		{"a rack point", ld.Verbatim{Text: "XIC(Local:1:I.Data.3)OTE(B);", Operands: []string{"B"}}, "names rack point Local:1:I.Data.3"},
		{"text that is no rung", ld.Verbatim{Text: "COP(Src[0],Dst[0],10", Operands: []string{"Src", "Dst"}}, "does not parse as a rung"},
		// A timer, counter or MSG instance would go out with no preset (a
		// TON done at once): only a block call carries one.
		{"a timer instance", ld.Verbatim{Text: "XIC(A)TON(T1,?,?);", Operands: []string{"A", "T1"}}, "names T1, a TIMER instance"},
		{"a timer array element", ld.Verbatim{Text: "XIC(A)TON(Ts[1],?,?);", Operands: []string{"A", "Ts"}}, "names Ts, a TIMER instance"},
		{"a counter instance", ld.Verbatim{Text: "XIC(A)CTU(C1,?,?);", Operands: []string{"A", "C1"}}, "names C1, a COUNTER instance"},
		{"a MSG instance", ld.Verbatim{Text: "XIC(A)MSG(M1);", Operands: []string{"A", "M1"}}, "names M1, a MESSAGE instance"},
	}
	for _, c := range cases {
		c.keep.Reason = "kept"
		src := verbatimProgram(c.keep, "(* @allow logix/verbatim-operands: try *)\n")
		src = strings.Replace(src, "LD\n", "VAR T1 : TON; Ts : ARRAY[0..3] OF TON; C1 : CTU; M1 : READ; END_VAR\nLD\n", 1)
		raw, diags, err := Write(src, Options{Controller: "C"})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if raw != nil || !hasDiag(diags, ruleVerbatimOperands, c.want) {
			t.Errorf("%s: want %s %q:\n%s", c.name, ruleVerbatimOperands, c.want, joinDiags(diags))
		}
	}
	// Folded: Logix names fold case, so do the operands.
	keep := ld.Verbatim{Text: "COP(src[0],DST[0],10);", Operands: []string{"Src", "Dst"}, Reason: "kept"}
	if _, diags, err := Write(verbatimProgram(keep, ""), Options{Controller: "C"}); err != nil || len(diags) > 0 {
		t.Errorf("folded names: %v\n%s", err, joinDiags(diags))
	}
}

// Every way out of the writer sends the rung back as its text, not only
// Write: logix serve and deploy's sessions write through these alone.
// And every one refuses a rung whose operands are not its text's.
func TestVerbatimRungWrittenByEveryEntryPoint(t *testing.T) {
	keep := ld.Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Reason: "COP reads past its source"}
	prog := func(v ld.Verbatim) string {
		return "PROGRAM P\nVAR_EXTERNAL A : BOOL; B : BOOL; Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR\nLD\n" +
			"  RUNG r0 A ( B )\n  RUNG keep (* " + v.Pragma() + " *)\nEND_LD\nEND_PROGRAM\n"
	}
	src := prog(keep)
	bad := keep
	bad.Operands = []string{"Src"}
	opts := func() Options { return Options{Controller: "C"} }
	type entry struct {
		name string
		run  func(src string) ([]byte, []Diag, error)
	}
	for _, e := range []entry{
		{"Write", func(src string) ([]byte, []Diag, error) { return Write(src, opts()) }},
		{"WriteRungs", func(src string) ([]byte, []Diag, error) { return WriteRungs(src, opts()) }},
		{"WriteRoutine", func(src string) ([]byte, []Diag, error) { return WriteRoutine("P.ld", src, opts()) }},
		{"WriteProgramPartial", func(src string) ([]byte, []Diag, error) { return WriteProgramPartial("P.ld", src, opts()) }},
		{"WriteSkeleton", func(src string) ([]byte, []Diag, error) { return WriteSkeleton("P.ld", src, opts()) }},
	} {
		out, diags, err := e.run(src)
		// A skeleton's program is a placeholder: no rung of it is written.
		skeleton := e.name == "WriteSkeleton"
		if err != nil || len(diags) > 0 || out == nil || (!skeleton && !strings.Contains(string(out), "COP(Src[0],Dst[0],10);")) {
			t.Errorf("%s: %v (%d bytes), want the rung's text written\n%s", e.name, err, len(out), joinDiags(diags))
		}
		out, diags, err = e.run(prog(bad))
		if out != nil || (err == nil && !hasDiag(diags, ruleVerbatimOperands, "")) {
			t.Errorf("%s: an operand mismatch wrote %d bytes (%v)\n%s", e.name, len(out), err, joinDiags(diags))
		}
	}
	if _, err := CodeValues("P.ld", src, opts()); err != nil {
		t.Errorf("CodeValues: %v", err)
	}
	// A tab between the words is the pragma; a near miss is no comment on
	// an empty rung: neither is ever written as NOP().
	tab := strings.Replace(src, "@logix verbatim", "@logix\tverbatim", 1)
	if out, diags, err := Write(tab, opts()); err != nil || len(diags) > 0 || !strings.Contains(string(out), "COP(Src[0],Dst[0],10);") {
		t.Errorf("Write, a tab: %v\n%s", err, joinDiags(diags))
	}
	near := strings.Replace(src, "@logix verbatim", "@logix-verbatim", 1)
	if out, _, err := Write(near, opts()); err == nil || out != nil || !strings.Contains(err.Error(), "reads like a verbatim pragma but is not one") {
		t.Errorf("Write, a near miss: %v (%d bytes), want it refused", err, len(out))
	}
}

// The manifest tags a verbatim rung's operands name are among the tags the
// program names without declaring them: the rung writes, its operands
// counted as the tags they are.
func TestVerbatimRungOperandsAreImplicitTags(t *testing.T) {
	keep := ld.Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Reason: "kept"}
	src := "PROGRAM P\nLD\n  RUNG r0 A ( B )\n  RUNG keep (* " + keep.Pragma() + " *)\nEND_LD\nEND_PROGRAM\n"
	raw, diags, err := Write(src, Options{Controller: "C", Tags: map[string]string{"A": "BOOL", "B": "BOOL", "Src": "ARRAY[0..9] OF DINT", "Dst": "ARRAY[0..9] OF DINT"}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v\n%s", err, joinDiags(diags))
	}
	for _, want := range []string{`<Tag Name="Src" `, `<Tag Name="Dst" `, "COP(Src[0],Dst[0],10);"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the write lacks %s", want)
		}
	}
}

// A verbatim rung in a block's logic (an Add-On Instruction's routine, where
// the import keeps the COP it cannot carry) goes back there the same way.
func TestVerbatimRungInAOILogicWritten(t *testing.T) {
	keep := ld.Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Reason: "COP reads past its source"}
	src := "FUNCTION_BLOCK Blk\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Done : BOOL; END_VAR\nVAR Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR\nLD\n" +
		"  RUNG r0 Go ( Done )\n  RUNG keep (* " + keep.Pragma() + " *)\nEND_LD\nEND_FUNCTION_BLOCK\n" +
		"PROGRAM P\nVAR_EXTERNAL A : BOOL; B : BOOL; END_VAR\nVAR b : Blk; END_VAR\nLD\n  RUNG r0 A b:Blk() ( B )\nEND_LD\nEND_PROGRAM\n"
	var warned []string
	raw, diags, err := Write(src, Options{Controller: "C", Warn: func(s string) { warned = append(warned, s) }})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v\n%s", err, joinDiags(diags))
	}
	doc := string(raw)
	aoi := doc[strings.Index(doc, `<AddOnInstructionDefinition Name="Blk"`):]
	aoi = aoi[:strings.Index(aoi, "</AddOnInstructionDefinition>")]
	if !strings.Contains(aoi, "COP(Src[0],Dst[0],10);") {
		t.Errorf("the block's logic lacks the kept rung:\n%s", aoi)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "block Blk") || !strings.Contains(warned[0], "rung keep is kept as Logix text") {
		t.Errorf("warnings %q, want one naming the block and the rung", warned)
	}
}

// A promoted program tag (<Program>_<Tag>, target.logix.programs) in the
// text goes back under its own name, as in every other rung: the import
// renamed it with the same function.
func TestVerbatimRungProgramTagsRenamedBack(t *testing.T) {
	keep := ld.Verbatim{Text: "COP(Line_Recipe[0],Dst[0],10);", Operands: []string{"Line_Recipe", "Dst"}, Reason: "kept"}
	src := "PROGRAM Line_Ladder\nVAR_EXTERNAL Run : BOOL; Line_Recipe : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR\nLD\n  RUNG keep (* " + keep.Pragma() + " *)\nEND_LD\nEND_PROGRAM\n"
	raw, diags, err := Write(src, Options{Controller: "Mini", Program: "Line", Routine: "Ladder", AllTags: true,
		Tags:        map[string]string{"Run": "BOOL", "Line_Recipe": "ARRAY[0..9] OF DINT", "Dst": "ARRAY[0..9] OF DINT"},
		ProgramTags: map[string]ProgramTag{"line_recipe": {"Line", "Recipe"}}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v\n%s", err, joinDiags(diags))
	}
	if rungs := writtenRungs(t, raw, "Line"); len(rungs) != 1 || strings.TrimSpace(rungs[0].Text) != "COP(Recipe[0],Dst[0],10);" {
		t.Errorf("rungs %+v, want the program tag under its own name", rungs)
	}
}

// An @allow logix/verbatim-rung is a warning's pragma, so the writer does
// not call it one that switches nothing off; an @allow of an error rule
// still is.
func TestAllowVerbatimRungIsNotANoOp(t *testing.T) {
	src := "PROGRAM P\n(* @allow logix/verbatim-rung: the COP rung waits on its mapping *)\n(* @allow logix/coil-position: no reason to *)\nVAR_EXTERNAL A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG r0 A ( B )\nEND_LD\nEND_PROGRAM\n"
	_, warnings, err := CheckProgramWarnings("P.ld", src, nil)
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
