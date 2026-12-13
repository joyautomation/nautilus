package ld

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/lang/st"
)

// A routine with one rung nautilus cannot carry, kept as Logix text
// between two it can.
var verbatimRungSrc = `PROGRAM p
VAR_EXTERNAL A : BOOL; B : BOOL; Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR
LD
  RUNG before (* B follows A *)
    A ( B )

  RUNG keep (* ` + Verbatim{Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Comment: "copy (* the *) recipe", Reason: "COP reads past its source"}.Pragma() + ` *)

  RUNG after (* B again *)
    A ( B )
END_LD
END_PROGRAM`

func TestGraphCarriesAVerbatimRung(t *testing.T) {
	m, err := Graph(verbatimRungSrc)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Rungs) != 3 {
		t.Fatalf("rungs = %d, want 3", len(m.Rungs))
	}
	r := m.Rungs[1]
	want := &Verbatim{Vendor: "logix", Text: "COP(Src[0],Dst[0],10);", Operands: []string{"Src", "Dst"}, Comment: "copy (* the *) recipe", Reason: "COP reads past its source"}
	if r.Name != "keep" || !reflect.DeepEqual(r.Verbatim, want) || len(r.Elements) != 0 || len(r.Coils) != 0 {
		t.Errorf("rung keep = %+v (verbatim %+v), want the verbatim rung with no elements", r, r.Verbatim)
	}
	for _, other := range []Rung{m.Rungs[0], m.Rungs[2]} {
		if other.Verbatim != nil {
			t.Errorf("rung %s is marked verbatim", other.Name)
		}
	}
}

func TestTranspileRefusesAVerbatimRung(t *testing.T) {
	_, err := Transpile(verbatimRungSrc)
	var ve *VerbatimError
	if !errors.As(err, &ve) || ve.Rung != "keep" || ve.Line != 7 || ve.Reason != "COP reads past its source" {
		t.Fatalf("Transpile = %v, want a VerbatimError for rung keep on line 7", err)
	}
	if !strings.Contains(err.Error(), "or write it for any target but Logix") {
		t.Errorf("message: %v", err)
	}
}

// Let through, the rung reads and writes each operand and nothing else;
// the rungs around it compile as before.
func TestTranspileAllowVerbatimTouchesTheOperands(t *testing.T) {
	out, _, err := TranspileWithOptions(verbatimRungSrc, TranspileOptions{AllowVerbatim: true})
	if err != nil {
		t.Fatal(err)
	}
	keep := out[strings.Index(out, "// RUNG keep"):strings.Index(out, "// RUNG after")]
	if got := strings.Join(strings.Fields(keep), " "); got != "// RUNG keep Src := Src Dst := Dst NETWORK" {
		t.Errorf("the verbatim rung's network:\n%s", out)
	}
	if strings.Contains(out, "COP") {
		t.Errorf("the vendor's text reached the netlist:\n%s", out)
	}
	stSrc, err := fbd.TranspileLadder(out)
	if err != nil {
		t.Fatal(err)
	}
	compileST(t, stSrc)

	// No operands: nothing at all.
	noOps := strings.Replace(verbatimRungSrc, ", operands: 'Src, Dst'", "", 1)
	if noOps == verbatimRungSrc {
		t.Fatal("the operands key was not in the source")
	}
	out, _, err = TranspileWithOptions(noOps, TranspileOptions{AllowVerbatim: true})
	if err != nil || strings.Contains(out, ":= Src") {
		t.Errorf("a verbatim rung with no operands: %v\n%s", err, out)
	}
}

func TestVerbatimRungRefusesElementsAndBadPragmas(t *testing.T) {
	for _, c := range []struct{ name, from, to, want string }{
		{"elements beside it", "COP reads past its source' *)\n", "COP reads past its source' *)\n    A ( B )\n", "has no elements of its own"},
		{"no reason", ", reason: 'COP reads past its source'", "", "needs reason"},
		{"bad operand", "operands: 'Src, Dst'", "operands: 'Src[0]'", "is not a name"},
	} {
		src := strings.Replace(verbatimRungSrc, c.from, c.to, 1)
		if src == verbatimRungSrc {
			t.Fatalf("%s: the replacement did not apply", c.name)
		}
		if _, err := Graph(src); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: Graph = %v, want %q", c.name, err, c.want)
		}
		for _, allow := range []bool{false, true} {
			_, _, err := TranspileWithOptions(src, TranspileOptions{AllowVerbatim: allow})
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "line 7") {
				t.Errorf("%s (allow %v): Transpile = %v, want %q on line 7", c.name, allow, err, c.want)
			}
		}
	}
}

// The editor leaves a verbatim rung as it is: it edits around it, but not
// inside it, and does not rename or delete a name its text uses.
func TestEditorKeepsAVerbatimRung(t *testing.T) {
	header := strings.Split(verbatimRungSrc, "\n")[6]
	src := strings.Replace(verbatimRungSrc, "Dst : ARRAY[0..9] OF DINT; END_VAR", "Dst : ARRAY[0..9] OF DINT; C : BOOL; END_VAR", 1)
	for _, op := range []EditOp{
		{Type: "insert", Rung: "before", Kind: "contact", Ref: "C", Index: 0},
		{Type: "addRung", Name: "more", After: "keep"},
		{Type: "setRungComment", Rung: "after", Text: "B, again"},
		{Type: "renameVar", Name: "C", NewName: "CC"},
		{Type: "renameRung", Rung: "keep", Name: "kept"},
	} {
		edits, err := ApplyEdit(src, op)
		if err != nil {
			t.Fatalf("%s: %v", op.Type, err)
		}
		out := applyTextEdits(src, edits)
		if out == src {
			t.Errorf("%s did nothing", op.Type)
		}
		want := header
		if op.Type == "renameRung" {
			want = strings.Replace(header, "RUNG keep", "RUNG kept", 1)
		}
		if !strings.Contains(out, want+"\n") {
			t.Errorf("%s changed the verbatim rung's header:\n%s", op.Type, out)
		}
		if _, _, err := TranspileWithOptions(out, TranspileOptions{AllowVerbatim: true}); err != nil {
			t.Errorf("%s: %v\n%s", op.Type, err, out)
		}
	}
	zero := 0
	for _, op := range []EditOp{
		{Type: "insert", Rung: "keep", Kind: "contact", Ref: "C", Index: 0},
		{Type: "setRungComment", Rung: "keep", Text: "a new comment"},
		{Type: "move", Rung: "before", Coil: &zero, ToRung: "keep", ToCoil: true},
	} {
		if _, err := ApplyEdit(src, op); err == nil || !strings.Contains(err.Error(), "kept as Logix text") {
			t.Errorf("%s inside the verbatim rung: %v, want it refused", op.Type, err)
		}
	}
	for _, op := range []EditOp{
		{Type: "renameVar", Name: "Src", NewName: "Source"}, // an operand
		{Type: "renameVar", Name: "dst", NewName: "Dest"},   // an operand, its case aside
		{Type: "deleteVar", Name: "Src"},
	} {
		if _, err := ApplyEdit(src, op); err == nil || !strings.Contains(err.Error(), "rung keep (line 7) is kept as Logix text that names it") {
			t.Errorf("%s %s: %v, want it refused", op.Type, op.Name, err)
		}
	}
	// A name only in the text (not listed as an operand) is refused too.
	textOnly := strings.Replace(src, "operands: 'Src, Dst'", "operands: 'Src'", 1)
	if _, err := ApplyEdit(textOnly, EditOp{Type: "renameVar", Name: "Dst", NewName: "Dest"}); err == nil {
		t.Errorf("renameVar of a name only in the verbatim text was not refused")
	}
}

func TestVerbatimUses(t *testing.T) {
	v := Verbatim{Text: "XIC(Run)MOV(16#FF,Out.Word[2])TON(T1,?,?);", Operands: []string{"Extra"}}
	for name, want := range map[string]bool{"run": true, "Out": true, "Word": true, "T1": true, "extra": true,
		"FF": false, "XI": false, "Ru": false, "T": false, "1": false} {
		if got := v.Uses(name); got != want {
			t.Errorf("Uses(%q) = %v, want %v", name, got, want)
		}
	}
}

// LD001 counts a verbatim rung as a writer of each operand: a coil on one
// is reported once, naming the rung, and @allow logix/verbatim-rung on the
// POU switches it off.
func TestLintVerbatimRungIsAWriter(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL A : BOOL; B : BOOL; D : BOOL; END_VAR
LD
  RUNG drive (* B follows A *)
    A ( B )

  RUNG keep (* ` + Verbatim{Text: "XIC(A)OTE(B)OTE(D);", Operands: []string{"A", "B", "D"}, Reason: "kept"}.Pragma() + ` *)

  RUNG other (* D follows A *)
    A ( D )
END_LD
END_PROGRAM`
	ld001 := func(fs []lint.Finding) []lint.Finding {
		var out []lint.Finding
		for _, f := range fs {
			if f.Rule == "LD001" {
				out = append(out, f)
			}
		}
		return out
	}
	fs := ld001(Lint(src, lint.Defaults()))
	if len(fs) != 2 {
		t.Fatalf("LD001 findings = %+v, want B (coil before the rung) and D (coil after it)", fs)
	}
	if fs[0].Line != 7 || !strings.Contains(fs[0].Message, "B has a coil, ( B ) on rung drive (line 4), and rung keep (line 7) names B too") ||
		!strings.Contains(fs[0].Message, "which switches off only this finding: the rung itself stays refused") {
		t.Errorf("B: %+v", fs[0])
	}
	if fs[1].Line != 9 || !strings.Contains(fs[1].Message, "D has a coil, ( D ) on rung other (line 9), and rung keep (line 7)") {
		t.Errorf("D: %+v", fs[1])
	}
	// A coil on a member, an element or a bit of an operand is on it too.
	parts := `PROGRAM p
VAR_EXTERNAL A : BOOL; M : Motor; Arr : ARRAY[0..3] OF BOOL; Status : DINT; END_VAR
LD
  RUNG keep (* ` + Verbatim{Text: "COP(M,Arr,1);", Operands: []string{"M", "Arr", "Status"}, Reason: "kept"}.Pragma() + ` *)

  RUNG drive (* parts of them *)
    A ( M.Run ) ( Arr[2] ) ( Status.3 )
END_LD
END_PROGRAM`
	var got []string
	for _, f := range ld001(Lint(parts, lint.Defaults())) {
		got = append(got, strings.SplitN(f.Message, " ", 2)[0])
		if f.Line != 6 || !strings.Contains(f.Message, "rung keep (line 4)") {
			t.Errorf("member/element/bit: %+v", f)
		}
	}
	if strings.Join(got, " ") != "M.Run Arr[2] Status.3" {
		t.Errorf("member/element/bit coils reported: %v, want M.Run Arr[2] Status.3", got)
	}
	allowed := strings.Replace(src, "PROGRAM p\n", "PROGRAM p\n(* @allow logix/verbatim-rung: the COP rung waits on #1 *)\n", 1)
	if fs := ld001(Lint(allowed, lint.Defaults())); len(fs) != 0 {
		t.Errorf("with @allow logix/verbatim-rung: %+v, want none", fs)
	}
	// Two verbatim rungs on one name: neither is known to write it.
	two := strings.Replace(src, "    A ( B )\n", "", 1)
	two = strings.Replace(two, "RUNG drive (* B follows A *)", "RUNG drive (* "+Verbatim{Text: "OTE(B);", Operands: []string{"B"}, Reason: "kept"}.Pragma()+" *)", 1)
	for _, f := range ld001(Lint(two, lint.Defaults())) {
		if strings.Contains(f.Message, "B has") {
			t.Errorf("two verbatim rungs: %+v", f)
		}
	}
}

// AnalysisSource writes each verbatim rung as the rung Transpile lets
// through: the same statements, every line where it was, so a runtime
// composed from it for analysis names the same lines.
func TestAnalysisSourceMatchesAllowVerbatim(t *testing.T) {
	unnamed := strings.Replace(verbatimRungSrc, "RUNG keep ", "RUNG ", 1)
	noOps := strings.Replace(verbatimRungSrc, ", operands: 'Src, Dst'", "", 1)
	for _, src := range []string{verbatimRungSrc, unnamed, noOps} {
		out, changed := AnalysisSource(src)
		if !changed {
			t.Fatalf("nothing rewritten:\n%s", src)
		}
		if strings.Count(out, "\n") != strings.Count(src, "\n") || strings.Contains(out, "verbatim") {
			t.Fatalf("rewritten:\n%s", out)
		}
		got, err := Transpile(out)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		want, _, err := TranspileWithOptions(src, TranspileOptions{AllowVerbatim: true})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(want), " ") {
			t.Errorf("AnalysisSource then Transpile:\n%s\nTranspile allowing verbatim:\n%s", got, want)
		}
	}
	// A pragma that does not parse is left for Transpile to refuse.
	bad := strings.Replace(verbatimRungSrc, ", reason: 'COP reads past its source'", "", 1)
	if out, changed := AnalysisSource(bad); changed || out != bad {
		t.Errorf("a bad pragma was rewritten:\n%s", out)
	}
	if out, changed := AnalysisSource(emptyRungSrc); changed || out != emptyRungSrc {
		t.Errorf("a source with no verbatim rung was rewritten")
	}
}

// An operand the POU does not declare does not compile, at the rung: the
// list cannot name what is not there.
func TestVerbatimOperandMustBeDeclared(t *testing.T) {
	src := strings.Replace(verbatimRungSrc, "operands: 'Src, Dst'", "operands: 'Src, Nope'", 1)
	out, _, err := TranspileWithOptions(src, TranspileOptions{AllowVerbatim: true})
	if err != nil {
		t.Fatal(err)
	}
	stSrc, err := fbd.TranspileLadder(out)
	if err != nil {
		t.Fatal(err)
	}
	prog, err := st.Parse(stSrc)
	if err == nil {
		_, err = st.LowerWithOpts(prog, st.LowerOpts{})
	}
	if err == nil || !strings.Contains(err.Error(), "Nope") {
		t.Errorf("an undeclared operand compiled: %v", err)
	}
}

// A constant operand is only read: a write would not compile.
func TestVerbatimConstantOperandOnlyRead(t *testing.T) {
	src := strings.Replace(verbatimRungSrc, "END_VAR\nLD", "END_VAR\nVAR CONSTANT Lim : DINT := 10; END_VAR\nLD", 1)
	src = strings.Replace(src, "operands: 'Src, Dst'", "operands: 'Src, Lim'", 1)
	out, _, err := TranspileWithOptions(src, TranspileOptions{AllowVerbatim: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Lim := Lim") || !strings.Contains(out, "Src := Src") {
		t.Errorf("constant operand:\n%s", out)
	}
	stSrc, err := fbd.TranspileLadder(out)
	if err != nil {
		t.Fatal(err)
	}
	compileST(t, stSrc)
	if a, _ := AnalysisSource(src); strings.Contains(a, "Lim := Lim") {
		t.Errorf("AnalysisSource writes the constant:\n%s", a)
	}
}

// verbatimHeaderSrc is a routine whose second rung has header comment c.
func verbatimHeaderSrc(c string) string {
	return "PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; Src : ARRAY[0..9] OF DINT; END_VAR\nLD\n  RUNG r0\n    A ( B )\n  RUNG keep (* " + c + " *)\nEND_LD\nEND_PROGRAM\n"
}

// The pragma's words may be split by any whitespace, as logix/pragma.Scan
// reads them: a tab is the pragma, never a comment on an empty rung.
func TestVerbatimPragmaAnyWhitespace(t *testing.T) {
	for _, c := range []string{
		"@logix\tverbatim text: 'COP(Src[0],Src[1],1);', operands: 'Src', reason: 'kept'",
		"@logix verbatim\ttext: 'COP(Src[0],Src[1],1);', operands: 'Src', reason: 'kept'",
		"@logix\n     verbatim text: 'COP(Src[0],Src[1],1);',\n     operands: 'Src', reason: 'kept'",
	} {
		src := verbatimHeaderSrc(c)
		m, err := Graph(src)
		if err != nil || len(m.Rungs) != 2 || m.Rungs[1].Verbatim == nil || m.Rungs[1].Verbatim.Text != "COP(Src[0],Src[1],1);" {
			t.Errorf("%q: graph %v, want the verbatim rung", c, err)
		}
		var ve *VerbatimError
		if _, err := Transpile(src); !errors.As(err, &ve) {
			t.Errorf("%q: transpile %v, want a VerbatimError", c, err)
		}
	}
}

// A header comment that reads like the pragma and is not it is refused by
// the graph and by Transpile alike: never an empty rung, which every
// writer writes as one.
func TestVerbatimNearMissRefused(t *testing.T) {
	for _, c := range []string{
		"kept: @logix verbatim text: 'COP(Src[0],Src[1],1);', reason: 'kept'",
		"@ logix verbatim text: 'COP(Src[0],Src[1],1);', reason: 'kept'",
		"@logix-verbatim text: 'COP(Src[0],Src[1],1);', reason: 'kept'",
		"@siemens verbatim text: 'X;', reason: 'kept'",
		"@LOGIX VERBATIMtext: 'X;', reason: 'kept'",
		// any separator between the words (the rule id is logix/verbatim-rung)
		"@logix/verbatim text: 'X;', reason: 'kept'",
		"@logix,verbatim text: 'X;', reason: 'kept'",
		"@logix=verbatim text: 'X;', reason: 'kept'",
		"@logix+verbatim text: 'X;', reason: 'kept'",
		"@logix; verbatim text: 'X;', reason: 'kept'",
		"@logix\\verbatim text: 'X;', reason: 'kept'",
		"@logix (verbatim) text: 'X;', reason: 'kept'",
		"@logix 'verbatim' text: 'X;', reason: 'kept'",
		"@logix\nkept\nverbatim",
		// a pragma with a typo: the @ dropped, the word misspelled
		"logix verbatim text: 'COP(Src[0],Src[1],1);', reason: 'kept'",
		"@logix verbatm text: 'COP(Src[0],Src[1],1);', reason: 'kept'",
		"TEXT : 'COP(Src[0],Src[1],1);'",
	} {
		src := verbatimHeaderSrc(c)
		if _, err := Graph(src); err == nil || !strings.Contains(err.Error(), "reads like a verbatim pragma but is not one") {
			t.Errorf("%q: graph %v, want the near miss refused", c, err)
		}
		if _, err := Transpile(src); err == nil || !strings.Contains(err.Error(), "reads like a verbatim pragma but is not one") {
			t.Errorf("%q: transpile %v, want the near miss refused", c, err)
		}
	}
	// A comment that only talks about the pragma is a comment, and so is a
	// text: key on a rung with elements of its own.
	for _, src := range []string{
		verbatimHeaderSrc("kept as logix verbatim text by the import"),
		verbatimHeaderSrc("the context: no key here"),
		"PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG r0 (* text: the operator's start *)\n    A ( B )\nEND_LD\nEND_PROGRAM\n",
	} {
		if _, err := Graph(src); err != nil {
			t.Errorf("a plain comment: %v\n%s", err, src)
		}
	}
}

// AnalysisSource finds the pragma in any case, as the graph does, so an
// upper-case pragma gets the same analysis as a lower-case one.
func TestAnalysisSourceAnyCase(t *testing.T) {
	src := verbatimHeaderSrc("@LOGIX VERBATIM text: 'COP(Src[0],Src[1],1);', operands: 'Src', reason: 'kept'")
	if _, err := Graph(src); err != nil {
		t.Fatalf("graph: %v", err)
	}
	if out, changed := AnalysisSource(src); !changed || !strings.Contains(out, "Src := Src") {
		t.Errorf("AnalysisSource left the upper-case pragma alone:\n%s", out)
	}
}

// A value that runs over a line break is refused: the header comment's
// lines are joined with a space, which would change the text. A line
// break between the keys is whitespace.
func TestVerbatimValueOverALineBreakRefused(t *testing.T) {
	src := verbatimHeaderSrc("@logix verbatim text: 'COP(Src[0],\n    Src[1],1);', operands: 'Src', reason: 'kept'")
	if _, err := Graph(src); err == nil || !strings.Contains(err.Error(), "the text value runs over a line break") {
		t.Errorf("graph %v, want the line break refused", err)
	}
	if _, err := Transpile(src); err == nil || !strings.Contains(err.Error(), "the text value runs over a line break") {
		t.Errorf("transpile %v, want the line break refused", err)
	}
	if got, _ := AnalysisSource(src); got != src {
		t.Errorf("AnalysisSource rewrote a rung whose pragma is refused:\n%s", got)
	}
}
