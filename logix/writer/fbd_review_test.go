package writer_test

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/writer"
)

// What a Logix FBD routine would compute otherwise, or has no form for, is
// refused by name; nothing is written another way.

const reviewVars = `VAR_EXTERNAL A : BOOL; B : BOOL; Q : BOOL; Q2 : BOOL; L : REAL; H : REAL; R : REAL; N : DINT; M : DINT; END_VAR
`

func reviewSrc(vars, body string) string {
	return "PROGRAM P\n" + reviewVars + vars + "FBD\n" + body + "\nEND_FBD\nEND_PROGRAM"
}

func TestFBDRefusesWhatItCannotWrite(t *testing.T) {
	for _, c := range []struct{ name, vars, body, want string }{
		{"output binding", "VAR t : TON; END_VAR\n", "  t(IN := A, PT := T#1S, Q => Q)", "Logix FBD has no output binding"},
		{"ENO binding", "", "  R := ADD(L, H, ENO => Q)", "has no ENO to bind"},
		{"EN on a function", "", "  Q := AND(EN := A, B, Q2)", "has no enable input"},
		{"integer literals only", "", "  Q := GT(DIV(7, 2), 3)", "of whole numbers only"},
		{"array element into DIV", "VAR ARR : ARRAY[0..3] OF DINT; END_VAR\n", "  R := DIV(ARR[0], ARR[1])", "ARR[0] is DINT"},
		{"alias across networks", "", "  NETWORK\n  n1 = N\n  m1 = M\n  NETWORK\n  R := DIV(n1, m1)", "n1 is DINT"},
		{"integer block output", "", "  Q := GT(DIV(N, M), 3.0)", "is DINT, and Logix's GT"},
		{"DINT into BAND", "", "  Q := NE(DINT_TO_REAL(AND(N, M)), 0.0)", "takes BOOL only"},
		{"conversion through a connector", "VAR w2 : DINT; END_VAR\n", "  NETWORK\n  w = REAL_TO_DINT(L)\n  NETWORK\n  R := ADD(DINT_TO_REAL(w), 1.0)", "a Logix connector carries the value unconverted"},
		{"conversion into an undeclared member", "", "  S.X := REAL_TO_DINT(L)", "whose type this file does not declare"},
		{"instance called twice", "VAR t : TON; END_VAR\n", "  t(IN := A, PT := T#1S)\n  t(IN := B, PT := T#9S)", "t is called 2 times"},
		{"inline instance not declared", "", "  t : TON(IN := A, PT := T#5S)\n  Q := t.Q", "declare the instance in the header"},
		{"wire named like a tag", "", "  q = AND(A, B)\n  Q2 := q", "has the name of the VAR_EXTERNAL Q"},
		{"coil written twice", "", "  Q := A\n  Q := B", "Q is written by 2 statements"},
		{"TOF", "VAR t : TOF; END_VAR\n", "  t(IN := A, PT := T#1S)\n  Q := t.Q", "Logix FBD has no TOF block"},
		{"timer ACC into math", "VAR t : TON; END_VAR\n", "  t(IN := A, PT := T#10S)\n  N := DIV(TIME_TO_DINT(t.ET), 1000)", "is a timer's ACC"},
		{"NOT of an integer", "", "  N := NOT M", "NOT of M, an integer value"},
		{"EN on an Add-On Instruction", "VAR sc : Scaler; END_VAR\n", "  sc(EN := A, Raw := L)\n  R := sc.Value", "has no enable input"},
		{"TIME into a compare", "VAR t : TON; END_VAR\n", "  t(IN := A, PT := T#5S)\n  Q := EQ(t.ET, T#5S)", "is a TIME"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, diags := writeFBD(t, reviewSrc(c.vars, c.body))
			for _, d := range diags {
				if strings.Contains(d.Message, c.want) {
					return
				}
			}
			t.Errorf("diags %v, want %q", diags, c.want)
		})
	}
}

// A controller-scoped entry naming a VAR_EXTERNAL is stale: refused, as the
// ladder and ST writers do.
func TestFBDRefusesAStaleControllerScopedEntry(t *testing.T) {
	_, diags, err := writer.WriteRoutine("P.fbd", reviewSrc("", "  Q := A"), writer.Options{
		Controller: "C", Program: "P", Routine: "Main", ControllerScoped: []string{"A"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || !strings.Contains(diags[0].Message, "which is VAR_EXTERNAL, not a VAR") {
		t.Errorf("diags %v, want the stale entry refused", diags)
	}
}

// wiresOf is a written sheet's lines as "Kind Operand.Param -> Kind Operand.Param".
func wiresOf(sh l5x.FBDSheet) []string {
	el := map[string]l5x.FBDElement{}
	for _, e := range sh.Elements {
		el[e.ID] = e
	}
	name := func(e l5x.FBDElement) string {
		if e.Name != "" {
			return e.Kind + " " + e.Name
		}
		return e.Kind + " " + e.Operand
	}
	var out []string
	for _, w := range sh.Wires {
		out = append(out, fmt.Sprintf("%s.%s -> %s.%s", name(el[w.FromID]), w.FromParam, name(el[w.ToID]), w.ToParam))
	}
	return out
}

// A named argument lands on its own pin, not on its place in the call:
// SUB(IN2 := H, IN1 := L) is L - H; SEL's G is its selector.
func TestFBDNamedArgumentsByFormalName(t *testing.T) {
	for _, c := range []struct {
		body string
		want []string
	}{
		{"  R := SUB(IN2 := H, IN1 := L)", []string{"IRef L. -> Block SUB_01.SourceA", "IRef H. -> Block SUB_01.SourceB"}},
		{"  R := SEL(IN1 := H, G := A, IN0 := L)", []string{"IRef A. -> Block SEL_01.SelectorIn", "IRef L. -> Block SEL_01.In1", "IRef H. -> Block SEL_01.In2"}},
	} {
		f, diags := writeFBD(t, reviewSrc("", c.body))
		if len(diags) > 0 {
			t.Fatalf("%s: %v", c.body, diags)
		}
		got := strings.Join(wiresOf(onlySheet(t, f)), "\n")
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: no line %q in\n%s", c.body, w, got)
			}
		}
	}
}

// An alias wire read in a later network: its sheet carries the OCon, fed
// by the variable it renames.
func TestFBDAliasWireHasItsConnector(t *testing.T) {
	f, diags := writeFBD(t, reviewSrc("", "  NETWORK\n  n1 = N\n  NETWORK\n  R := ADD(DINT_TO_REAL(n1), 1.0)"))
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	_, r := routineOf(f, "P", "Main")
	body, err := l5x.ParseFBD(r)
	if err != nil || len(body.Sheets) != 2 {
		t.Fatalf("sheets %v %v", body, err)
	}
	if got := strings.Join(wiresOf(body.Sheets[0]), "\n"); got != "IRef N. -> OCon n1." {
		t.Errorf("sheet 1 lines %q, want the alias's OCon fed by N", got)
	}
}

// A program variable's initial value is its tag's Data; an array is a
// Logix array of its element type.
func TestFBDScalarInitializersAndArrays(t *testing.T) {
	f, diags := writeFBD(t, reviewSrc("VAR k : DINT := 7; g : REAL := 2.5; d : TIME := T#2S; on : BOOL := TRUE; arr : ARRAY[0..3] OF DINT; pts : ARRAY[0..1] OF Point; END_VAR\n",
		"  R := MUL(L, g)\n  Q := on"))
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	for name, want := range map[string]string{"k": "7", "g": "2.5", "d": "2000", "on": "true"} {
		tg := progTag(f, name)
		if tg == nil {
			t.Errorf("no tag %s", name)
			continue
		}
		if got := fmt.Sprint(tg.Value); got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	if tg := progTag(f, "arr"); tg == nil || tg.DataType != "DINT" || tg.Dimensions != "4" {
		t.Errorf("arr: %+v, want DINT[4]", tg)
	}
	if tg := progTag(f, "pts"); tg == nil || tg.DataType != "Point" || tg.Dimensions != "2" {
		t.Errorf("pts: %+v, want Point[2]", tg)
	}
}

// A REAL initializer in IEC's spelling (the import writes 1.0E6, not
// 1e+06) becomes the tag's value.
func TestFBDIECRealInitializers(t *testing.T) {
	f, diags := writeFBD(t, reviewSrc("VAR big : REAL := 1.0E6; tiny : REAL := 2.5E-5; END_VAR\n", "  R := MUL(big, tiny)"))
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	for name, want := range map[string]float64{"big": 1e6, "tiny": 2.5e-5} {
		tg := progTag(f, name)
		if tg == nil {
			t.Errorf("no tag %s", name)
			continue
		}
		got, err := strconv.ParseFloat(fmt.Sprint(tg.Value), 64)
		if err != nil || math.Abs(got-want) > want*1e-6 {
			t.Errorf("%s = %v, want %v", name, tg.Value, want)
		}
	}
}

// An Add-On Instruction instance's initializer (the import's stored
// configuration) is its context tag's Data: every input and output, the
// rest at the declared values. The block's interface is all it needs: a
// block whose body the ladder/ST writer could not lower still writes.
func TestFBDWritesAnAOIInitializerAsData(t *testing.T) {
	// Its sections interleave: Studio takes the data only in declaration
	// order (measured on Echo), which the palette's pin list is not.
	lib := "FUNCTION_BLOCK Scaler\nVAR_INPUT Raw : REAL; END_VAR\nVAR_OUTPUT Value : REAL; END_VAR\nVAR_INPUT RawMax : REAL := 100.0; END_VAR\n" +
		"VAR_EXTERNAL Shared : REAL; END_VAR\nValue := Raw / RawMax + Shared;\nEND_FUNCTION_BLOCK\n"
	src := reviewSrc("VAR x : Scaler := (RawMax := 5.0); END_VAR\n", "  x(Raw := L)\n  R := x.Value")
	var warned []string
	out, diags, err := writer.WriteRoutine("P.fbd", src, writer.Options{
		Controller: "C", Program: "P", Routine: "Main", Libs: []string{lib}, Warn: func(s string) { warned = append(warned, s) },
	})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	want := `<Tag Name="x" TagType="Base" DataType="Scaler" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Structure DataType="Scaler">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
<DataValueMember Name="Raw" DataType="REAL" Radix="Float" Value="0.0"/>
<DataValueMember Name="Value" DataType="REAL" Radix="Float" Value="0.0"/>
<DataValueMember Name="RawMax" DataType="REAL" Radix="Float" Value="5.0"/>
</Structure>
</Data>
</Tag>`
	if !strings.Contains(string(out), want) || len(warned) > 0 {
		t.Errorf("routine:\n%s\nwarnings %q; want x's data and no warning", out, warned)
	}
	// naut check and the editor: nothing to say.
	diags, warnings, err := writer.CheckProgramWarnings("P.fbd", src, nil, lib)
	if err != nil || len(diags) > 0 || len(warnings) > 0 {
		t.Errorf("CheckProgramWarnings: %v %v %v, want nothing", diags, warnings, err)
	}
	// What it cannot write is refused by name, never written in part.
	for _, c := range []struct{ vars, lib, want string }{
		{"VAR x : Scaler := (RawMx := 5.0); END_VAR\n", lib, "x: Scaler has no input or output RawMx (it has Raw, Value, RawMax)"},
		{"VAR x : Scaler := (RawMax := fast); END_VAR\n", lib, `x: Scaler parameter RawMax: initial value "fast" is not a REAL literal`},
		{"VAR x : Scaler := (RawMax := 5.0); END_VAR\n", "", "x: no FUNCTION_BLOCK Scaler is in scope"},
	} {
		var libs []string
		if c.lib != "" {
			libs = []string{c.lib}
		}
		diags, err := writer.CheckProgram("P.fbd", reviewSrc(c.vars, "  x(Raw := L)\n  R := x.Value"), libs...)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range diags {
			found = found || strings.Contains(d.Message, c.want)
		}
		if !found {
			t.Errorf("%s: diags = %v, want %q", c.vars, diags, c.want)
		}
	}
}

// A compare of a timer's ACC (the import's TIME_TO_DINT(t.ET)) gives the
// same answer in REAL, so it writes.
func TestFBDComparesATimersACC(t *testing.T) {
	_, diags := writeFBD(t, reviewSrc("VAR t : TON; END_VAR\n", "  t(IN := A, PT := T#10S)\n  Q := GT(TIME_TO_DINT(t.ET), 3000.0)"))
	if len(diags) > 0 {
		t.Errorf("diags %v, want the compare written", diags)
	}
}

// A routine whose import drew some of Studio's wires on another element's
// box (two ORefs of one tag in one network are one coil) carries the
// importer's @logix-merged line. Writing it would give one box where
// Studio had two, so check and write refuse it, saying which box and
// which routine, and that the logic is fine.
func TestFBDRefusesAMergedImport(t *testing.T) {
	file := mergedLineLogic(t)
	wants := []string{"Line_Logic was imported from Logix", "ORef Either at 900,620 is drawn on the one at 900,600",
		"The logic is the same, and nothing in the import is wrong", "writes that tag in two statements",
		"cannot be written back, with the (* @logix-merged *) line or without it"}
	_, diags, err := writer.WriteRoutine("Line_Logic.fbd", file, writer.Options{Controller: "C", Program: "Line", Routine: "Logic"})
	if err != nil {
		t.Fatal(err)
	}
	checked, err := writer.CheckProgram("Line_Logic.fbd", file)
	if err != nil {
		t.Fatal(err)
	}
	for name, ds := range map[string][]writer.Diag{"write": diags, "check": checked} {
		d, ok := mergedRefusal(ds)
		if !ok {
			t.Errorf("%s: no refusal of the merged routine, got %v", name, ds)
			continue
		}
		for _, w := range wants {
			if !strings.Contains(d.Message, w) {
				t.Errorf("%s: refusal %q does not say %q", name, d.Message, w)
			}
		}
		if strings.Contains(d.Message, "delete the") {
			t.Errorf("%s: a second ORef cannot be written either way, but the refusal offers deleting the line: %q", name, d.Message)
		}
	}
}

// An IRef Studio left unwired has no box the diagram can draw: the
// refusal names it as dropped and offers the explicit edit, deleting the
// (* @logix-merged *) line, after which the routine writes without it.
func TestFBDOffersToDropAnUnwiredIRef(t *testing.T) {
	doc, _ := fbdExport(t)
	old := `<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`
	if !strings.Contains(string(doc), old) {
		t.Fatal("fixture edit does not apply")
	}
	src := strings.Replace(string(doc), old, old+"\n"+`<IRef ID="48" X="60" Y="900" Operand="Permit" HideDesc="false"/>`, 1)
	f, err := l5x.Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	file := string(p.Files["Line_Logic.fbd"])
	if !strings.Contains(file, "(* @logix-merged 1: IRef Permit at 60,900 is read by nothing") {
		t.Fatalf("no @logix-merged line for the unwired IRef:\n%s", file)
	}
	opts := writer.Options{Controller: "C", Program: "Line", Routine: "Logic"}
	_, diags, err := writer.WriteRoutine("Line_Logic.fbd", file, opts)
	if err != nil {
		t.Fatal(err)
	}
	d, ok := mergedRefusal(diags)
	if !ok || !strings.Contains(d.Message, "IRef Permit at 60,900 is read by nothing, so it is dropped") || !strings.Contains(d.Message, "delete the (* @logix-merged *) line") {
		t.Fatalf("refusal %v", diags)
	}
	var kept []string
	for _, l := range strings.Split(file, "\n") {
		if !strings.HasPrefix(l, "(* @logix-merged") {
			kept = append(kept, l)
		}
	}
	out, diags, err := writer.WriteRoutine("Line_Logic.fbd", strings.Join(kept, "\n"), opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("with the line deleted: %v %v", err, diags)
	}
	if strings.Contains(string(out), `X="60" Y="900"`) {
		t.Errorf("the dropped IRef is written")
	}
}

// The literal-refs migration (a routine imported before the list gets it
// on its first edit) keeps the @logix-merged line, so the routine still
// refuses after it.
func TestFBDMergedLineOutlivesTheMigration(t *testing.T) {
	old := legacy(t, mergedLineLogic(t))
	x, y := 400, 400
	dragged := editFBD(t, old, fbd.EditOp{Type: "setLayout", Node: "c:Line_Differ", X: &x, Y: &y})
	if !strings.Contains(dragged, "@literal-refs") {
		t.Fatalf("the first edit wrote no list:\n%s", dragged)
	}
	for name, src := range map[string]string{"migrating drag": dragged, "then auto layout": editFBD(t, dragged, fbd.EditOp{Type: "clearLayout"})} {
		if !strings.Contains(src, "(* @logix-merged 1: ORef Either at 900,620 is drawn on the one at 900,600") {
			t.Errorf("%s dropped the @logix-merged line:\n%s", name, src)
		}
		ds, err := writer.CheckProgram("Line_Logic.fbd", src)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := mergedRefusal(ds); !ok {
			t.Errorf("%s: no longer refused: %v", name, ds)
		}
	}
}

func mergedRefusal(ds []writer.Diag) (writer.Diag, bool) {
	for _, d := range ds {
		if strings.Contains(d.Message, " was imported from Logix with ") {
			return d, true
		}
	}
	return writer.Diag{}, false
}

// mergedLineLogic is the fixture's Line_Logic imported with Either
// written through two ORefs: one coil, one merged wire. (Two IRefs of a
// tag keep their boxes in @own-boxes and refuse nothing.)
func mergedLineLogic(t *testing.T) string {
	t.Helper()
	doc, _ := fbdExport(t)
	src := string(doc)
	for _, r := range [][2]string{
		{`<ORef ID="59" X="900" Y="600" Operand="AlarmSeen"`, `<ORef ID="59" X="900" Y="600" Operand="Either"`},
	} {
		if !strings.Contains(src, r[0]) {
			t.Fatalf("fixture edit %q does not apply", r[0])
		}
		src = strings.Replace(src, r[0], r[1], 1)
	}
	f, err := l5x.Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	file := string(p.Files["Line_Logic.fbd"])
	if !strings.Contains(file, "(* @logix-merged 1: ") {
		t.Fatalf("the import did not mark the merge:\n%s", file)
	}
	return file
}

// One IRef of Latched (a tag the network also writes) feeds BXOR and a
// NOT two blocks read. The NOT's read is drawn on the coil's wire as two
// edges, at no one place, so its box cannot be kept: the import counts it
// (never skipped), the writer refuses and says the read is drawn at a new
// position, and with the line deleted the routine writes.
func TestFBDCoilReadThroughASharedNotIsMerged(t *testing.T) {
	doc, _ := fbdExport(t)
	src := string(doc)
	for _, r := range [][2]string{
		{`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`, `<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>` + "\n" + `<IRef ID="48" X="60" Y="900" Operand="Latched" HideDesc="false"/>`},
		{`<Wire FromID="40" ToID="78" ToParam="In2"/>`, `<Wire FromID="48" ToID="78" ToParam="In2"/>`},
		{`<Wire FromID="44" ToID="81" ToParam="In"/>`, `<Wire FromID="48" ToID="81" ToParam="In"/>`},
		{`<Wire FromID="43" ToID="76" ToParam="Set"/>`, `<Wire FromID="81" FromParam="Out" ToID="76" ToParam="Set"/>`},
	} {
		if strings.Count(src, r[0]) != 1 {
			t.Fatalf("fixture edit %q does not apply", r[0])
		}
		src = strings.Replace(src, r[0], r[1], 1)
	}
	f, err := l5x.Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	file := string(p.Files["Line_Logic.fbd"])
	if !strings.Contains(file, "BNOT_02 = NOT(Line_Latched)") || !strings.Contains(file, "SETD_01 : SR(S1 := BNOT_02") || !strings.Contains(file, "BOR_01 = OR(Stop, BNOT_02)") {
		t.Fatalf("the fixture edit did not read Latched through BNOT_02 into two blocks:\n%s", file)
	}
	if !strings.Contains(file, "(* @logix-merged 1: IRef Latched at 60,900 is drawn on its coil's wire at more than one place") {
		t.Fatalf("no @logix-merged line for the NOT's read:\n%s", file)
	}
	opts := writer.Options{Controller: "C", Program: "Line", Routine: "Logic"}
	_, diags, err := writer.WriteRoutine("Line_Logic.fbd", file, opts)
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := mergedRefusal(diags); !ok || !strings.Contains(d.Message, "at more than one place, so it is drawn at a new position") {
		t.Fatalf("refusal %v", diags)
	}
	var kept []string
	for _, l := range strings.Split(file, "\n") {
		if !strings.HasPrefix(l, "(* @logix-merged") {
			kept = append(kept, l)
		}
	}
	if _, diags, err := writer.WriteRoutine("Line_Logic.fbd", strings.Join(kept, "\n"), opts); err != nil || len(diags) > 0 {
		t.Fatalf("with the line deleted: %v %v", err, diags)
	}
}
