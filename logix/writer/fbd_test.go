package writer_test

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The FBD writer's gate: an imported FBD routine writes back as the
// routine the export carried, pin for pin. Each sheet's elements (kind,
// operand or connector, instruction, position) and every line between
// two of them (by element and pin) must be the export's, and each
// backing tag's stored settings its Data. This is compared with the
// ORIGINAL XML, not with a second import: a pin the table maps the wrong
// way round would import and write back consistently and still be wrong.

func fbdExport(t *testing.T) ([]byte, *l5x.File) {
	t.Helper()
	doc, err := os.ReadFile("../importer/testdata/fbd.L5X")
	if err != nil {
		t.Fatal(err)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	return doc, f
}

// writeImported imports the export and writes each complete FBD routine
// back, keyed by "Program/Routine".
func writeImported(t *testing.T, f *l5x.File) map[string]*l5x.File {
	t.Helper()
	return writeImportedWith(t, f, nil)
}

// writeImportedWith is writeImported with Options.Upload set to upload.
func writeImportedWith(t *testing.T, f *l5x.File, upload *writer.UploadTags) map[string]*l5x.File {
	t.Helper()
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// target.logix.controller-scoped, as the deploy reads it.
	var scoped []string
	for _, m := range regexp.MustCompile(`(?m)^\s+- \{ name: (\w+) \}`).FindAllStringSubmatch(string(p.Files["nautilus.yaml"]), -1) {
		scoped = append(scoped, m[1])
	}
	out := map[string]*l5x.File{}
	for _, r := range p.RoutineResults {
		if r.Language != "fbd" || r.File == "" {
			continue
		}
		if !r.Complete {
			t.Errorf("%s/%s: import incomplete: %v", r.Program, r.Routine, r.Reasons)
			continue
		}
		doc, diags, err := writer.WriteRoutine(r.File, string(p.Files[r.File]), writer.Options{
			Controller: f.Controller.Name, Program: r.Program, Routine: r.Routine,
			ControllerScoped: scoped, Upload: upload,
		})
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %v\n%s", r.File, err, diags, p.Files[r.File])
		}
		w, err := l5x.Parse(doc)
		if err != nil {
			t.Fatalf("%s: written L5X does not parse: %v\n%s", r.File, err, doc)
		}
		out[r.Program+"/"+r.Routine] = w
	}
	return out
}

func routineOf(f *l5x.File, program, routine string) (*l5x.Program, *l5x.Routine) {
	for _, p := range f.Controller.Programs {
		if p.Name != program {
			continue
		}
		for _, r := range p.Routines {
			if r.Name == routine && r.Type == "FBD" {
				return p, r
			}
		}
	}
	return nil, nil
}

// sheetView is one sheet as comparable strings.
type sheetView struct {
	els, lines []string
	visible    map[string]string // element key -> VisiblePins
}

// operandKey normalizes an operand: a number by value (the export's 3 is
// the import's 3.0), a promoted program tag back to its own name.
func operandKey(op string, rename map[string]string) string {
	if f, err := strconv.ParseFloat(op, 64); err == nil {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	base, rest, _ := strings.Cut(op, ".")
	if n, ok := rename[strings.ToLower(base)]; ok {
		base = n
	}
	if rest != "" {
		return base + "." + rest
	}
	return base
}

func viewOf(t *testing.T, r *l5x.Routine, rename map[string]string) map[int]sheetView {
	t.Helper()
	body, err := l5x.ParseFBD(r)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]sheetView{}
	for _, sh := range body.Sheets {
		v := sheetView{visible: map[string]string{}}
		key := map[string]string{}
		for _, el := range sh.Elements {
			if el.Kind == "TextBox" {
				continue
			}
			k := fmt.Sprintf("%s %s%s %s @%d,%d", el.Kind, el.Type, el.Name, operandKey(el.Operand, rename), el.X, el.Y)
			key[el.ID] = k
			v.els = append(v.els, k)
			if el.Kind == "Block" || el.Kind == "AddOnInstruction" {
				pins := append([]string(nil), el.VisiblePins...)
				sort.Strings(pins)
				v.visible[k] = strings.Join(pins, " ")
			}
		}
		for _, w := range sh.Wires {
			l := fmt.Sprintf("%s.%s -> %s.%s", key[w.FromID], w.FromParam, key[w.ToID], w.ToParam)
			if w.Feedback {
				l = "feedback " + l
			}
			v.lines = append(v.lines, l)
		}
		sort.Strings(v.els)
		sort.Strings(v.lines)
		out[sh.Number] = v
	}
	return out
}

func diffSorted(t *testing.T, what string, want, got []string) {
	t.Helper()
	w, g := strings.Join(want, "\n"), strings.Join(got, "\n")
	if w == g {
		return
	}
	in := map[string]int{}
	for _, s := range got {
		in[s]++
	}
	for _, s := range want {
		if in[s] > 0 {
			in[s]--
			continue
		}
		t.Errorf("%s: missing  %s", what, s)
	}
	out := map[string]int{}
	for _, s := range want {
		out[s]++
	}
	for _, s := range got {
		if out[s] > 0 {
			out[s]--
			continue
		}
		t.Errorf("%s: extra    %s", what, s)
	}
}

func TestFBDWritesBackTheExport(t *testing.T) {
	_, f := fbdExport(t)
	written := writeImported(t, f)
	if len(written) == 0 {
		t.Fatal("no FBD routine written")
	}
	for key, wf := range written {
		program, routine, _ := strings.Cut(key, "/")
		op, or := routineOf(f, program, routine)
		_, wr := routineOf(wf, program, routine)
		if or == nil || wr == nil {
			t.Fatalf("%s: routine missing (export %v, written %v)", key, or != nil, wr != nil)
		}
		// The import names a program tag <Program>_<Tag> (gap f); the
		// writer leaves the name to the deploy, so compare by the tag.
		rename := map[string]string{}
		for _, tg := range op.Tags {
			rename[strings.ToLower(program+"_"+tg.Name)] = tg.Name
		}
		want, got := viewOf(t, or, rename), viewOf(t, wr, rename)
		// Each sheet's description, and Studio's element-kind order (it
		// refuses another).
		ob, _ := l5x.ParseFBD(or)
		wb, _ := l5x.ParseFBD(wr)
		desc := map[int]string{}
		for _, sh := range ob.Sheets {
			desc[sh.Number] = strings.TrimSpace(sh.Description)
		}
		rank := map[string]int{"IRef": 0, "ORef": 1, "ICon": 2, "OCon": 3, "Block": 4, "AddOnInstruction": 5}
		for _, sh := range wb.Sheets {
			if got := strings.TrimSpace(sh.Description); got != desc[sh.Number] {
				t.Errorf("%s sheet %d: description %q, the export's %q", key, sh.Number, got, desc[sh.Number])
			}
			last := -1
			for _, el := range sh.Elements {
				if r := rank[el.Kind]; r < last {
					t.Errorf("%s sheet %d: %s %s after a later kind; Studio wants IRef, ORef, ICon, OCon, Block, AddOnInstruction", key, sh.Number, el.Kind, el.Operand)
				} else {
					last = r
				}
			}
		}
		if len(want) != len(got) {
			t.Errorf("%s: %d sheets written, the export has %d", key, len(got), len(want))
		}
		for n, ws := range want {
			gs := got[n]
			diffSorted(t, fmt.Sprintf("%s sheet %d element", key, n), ws.els, gs.els)
			diffSorted(t, fmt.Sprintf("%s sheet %d line", key, n), ws.lines, gs.lines)
			for k, pins := range ws.visible {
				if g, ok := gs.visible[k]; ok && g != pins && !strings.HasPrefix(k, "AddOnInstruction") {
					t.Errorf("%s sheet %d %s: VisiblePins %q, the export's %q", key, n, k, g, pins)
				}
			}
		}
		// Stored settings: each backing tag's Data where the export's
		// differs from a new tag's.
		wtags, wscope := map[string]*l5x.Tag{}, map[string]string{}
		for _, p := range wf.Controller.Programs {
			for _, tg := range p.Tags {
				wtags[strings.ToLower(tg.Name)] = tg
				wscope[strings.ToLower(tg.Name)] = "program"
			}
		}
		for _, tg := range wf.Controller.Tags {
			wtags[strings.ToLower(tg.Name)] = tg
			wscope[strings.ToLower(tg.Name)] = "controller"
		}
		escope := map[string]string{}
		for _, tg := range op.Tags {
			escope[strings.ToLower(tg.Name)] = "program"
		}
		for _, tg := range f.Controller.Tags {
			escope[strings.ToLower(tg.Name)] = "controller"
		}
		// A wired pin's Data is the controller's last value, not a
		// setting: only an unwired pin's is compared.
		wired, used := map[string]bool{}, map[string]bool{}
		body, _ := l5x.ParseFBD(or)
		for _, sh := range body.Sheets {
			op := map[string]string{}
			for _, el := range sh.Elements {
				op[el.ID] = strings.ToLower(el.Operand)
				if el.Kind == "Block" || el.Kind == "AddOnInstruction" {
					used[strings.ToLower(el.Operand)] = true
				}
			}
			for _, w := range sh.Wires {
				wired[op[w.ToID]+"."+strings.ToLower(w.ToParam)] = true
			}
		}
		// Each block's and instance's tag at the export's scope: an
		// instance found at controller scope goes back there.
		for name := range used {
			if ws, es := wscope[name], escope[name]; ws != "" && ws != es {
				t.Errorf("%s: tag %s written at %s scope, the export's is %s", key, name, ws, es)
			}
		}
		for _, tg := range append(append([]*l5x.Tag(nil), op.Tags...), f.Controller.Tags...) {
			if !strings.HasPrefix(tg.DataType, "FBD_") && tg.DataType != "DOMINANT_SET" && tg.DataType != "DOMINANT_RESET" && tg.DataType != "SELECT" {
				continue
			}
			w := wtags[strings.ToLower(tg.Name)]
			if w == nil {
				if used[strings.ToLower(tg.Name)] {
					t.Errorf("%s: backing tag %s of a block on the routine is not written", key, tg.Name)
				}
				continue // a backing tag of another routine's block
			}
			if w.DataType != tg.DataType {
				t.Errorf("%s: backing tag %s is %s, the export's %s", key, tg.Name, w.DataType, tg.DataType)
			}
			for _, pin := range settings(tg.DataType) {
				if wired[strings.ToLower(tg.Name)+"."+strings.ToLower(pin)] {
					continue
				}
				if a, b := member(tg, pin), member(w, pin); a != b {
					t.Errorf("%s: %s.%s = %v written, the export's %v", key, tg.Name, pin, b, a)
				}
			}
		}
	}
}

// settings are a backing type's input members, the ones a stored setting
// lives in.
func settings(dataType string) []string {
	switch dataType {
	case "FBD_BOOLEAN_AND", "FBD_BOOLEAN_OR":
		return []string{"In1", "In2", "In3", "In4", "In5", "In6", "In7", "In8"}
	case "FBD_BOOLEAN_XOR":
		return []string{"In1", "In2"}
	case "FBD_COMPARE", "FBD_MATH":
		return []string{"SourceA", "SourceB"}
	case "SELECT":
		return []string{"In1", "In2", "SelectorIn"}
	case "FBD_TIMER":
		return []string{"PRE"}
	case "DOMINANT_SET", "DOMINANT_RESET":
		return []string{"Out"}
	}
	return nil
}

func member(tg *l5x.Tag, name string) string {
	m, ok := tg.Value.(map[string]any)
	if !ok {
		return "<none>"
	}
	for k, v := range m {
		if strings.EqualFold(k, name) {
			if b, ok := v.(bool); ok {
				if b {
					return "1"
				}
				return "0"
			}
			return fmt.Sprint(v)
		}
	}
	return "<none>"
}

func writeFBD(t *testing.T, src string) (*l5x.File, []writer.Diag) {
	t.Helper()
	doc, diags, err := writer.WriteRoutine("P.fbd", src, writer.Options{Controller: "C", Program: "P", Routine: "Main"})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) > 0 {
		return nil, diags
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatalf("written L5X does not parse: %v\n%s", err, doc)
	}
	return f, nil
}

func onlySheet(t *testing.T, f *l5x.File) l5x.FBDSheet {
	t.Helper()
	_, r := routineOf(f, "P", "Main")
	if r == nil {
		t.Fatal("no FBD routine P/Main")
	}
	body, err := l5x.ParseFBD(r)
	if err != nil || len(body.Sheets) != 1 {
		t.Fatalf("sheets: %v %v", body, err)
	}
	return body.Sheets[0]
}

// A diagram drawn in nautilus, no layout: each function a block on a
// backing tag of its own (BAND_01, a BNOT for the NOT on the line), each
// read an IRef, each coil an ORef, placed left to right in Studio's
// element order, every wired pin visible.
func TestFBDWritesADiagramWithNoLayout(t *testing.T) {
	f, diags := writeFBD(t, `PROGRAM P
VAR_EXTERNAL A : BOOL; B : BOOL; Q : BOOL; L : REAL; H : REAL; Hi : BOOL; END_VAR
FBD
  Q := AND(A, NOT B, A)
  Hi := GT(L, H)
END_FBD
END_PROGRAM`)
	if diags != nil {
		t.Fatal(diags)
	}
	sh := onlySheet(t, f)
	var kinds []string
	byID := map[string]l5x.FBDElement{}
	for _, el := range sh.Elements {
		kinds = append(kinds, el.Kind+" "+el.Type+el.Operand)
		byID[el.ID] = el
		if el.X <= 0 || el.Y <= 0 {
			t.Errorf("%s %s placed at %d,%d", el.Kind, el.Operand, el.X, el.Y)
		}
	}
	want := []string{"IRef A", "IRef B", "IRef L", "IRef H", "ORef Q", "ORef Hi", "Block BANDBAND_01", "Block BNOTBNOT_01", "Block GTGT_01"}
	got := append([]string(nil), kinds...)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("elements %v, want %v", kinds, want)
	}
	order := map[string]int{"IRef": 0, "ORef": 1, "ICon": 2, "OCon": 3, "Block": 4, "AddOnInstruction": 5}
	for i := 1; i < len(sh.Elements); i++ {
		if order[sh.Elements[i].Kind] < order[sh.Elements[i-1].Kind] {
			t.Errorf("%s after %s: Studio refuses a sheet out of its element order", sh.Elements[i].Kind, sh.Elements[i-1].Kind)
		}
	}
	var lines []string
	for _, w := range sh.Wires {
		from, to := byID[w.FromID], byID[w.ToID]
		lines = append(lines, fmt.Sprintf("%s%s.%s>%s%s.%s", from.Kind, from.Operand, w.FromParam, to.Kind, to.Operand, w.ToParam))
		if to.Kind == "Block" && !contains(to.VisiblePins, w.ToParam) || from.Kind == "Block" && !contains(from.VisiblePins, w.FromParam) {
			t.Errorf("wire %s on a pin not in VisiblePins: Studio drops it", lines[len(lines)-1])
		}
	}
	sort.Strings(lines)
	wantLines := []string{
		"BlockBAND_01.Out>ORefQ.", "BlockBNOT_01.Out>BlockBAND_01.In2", "BlockGT_01.Dest>ORefHi.",
		"IRefA.>BlockBAND_01.In1", "IRefA.>BlockBAND_01.In3", "IRefB.>BlockBNOT_01.In",
		"IRefH.>BlockGT_01.SourceB", "IRefL.>BlockGT_01.SourceA",
	}
	if strings.Join(lines, "\n") != strings.Join(wantLines, "\n") {
		t.Errorf("lines:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(wantLines, "\n"))
	}
	for _, name := range []string{"BAND_01", "BNOT_01", "GT_01"} {
		tg := progTag(f, name)
		if tg == nil || member(tg, "EnableIn") != "1" {
			t.Errorf("backing tag %s: %+v, want it with Studio's Data", name, tg)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func progTag(f *l5x.File, name string) *l5x.Tag {
	for _, p := range f.Controller.Programs {
		for _, tg := range p.Tags {
			if strings.EqualFold(tg.Name, name) {
				return tg
			}
		}
	}
	return nil
}

// An instance initializer is the block's stored setting: its backing
// tag's Data (a TONR's PRE in ms, a latch that starts set), the pin left
// unwired, never a literal on it that would override a tuned value.
func TestFBDInitializerIsBackingTagData(t *testing.T) {
	f, diags := writeFBD(t, `PROGRAM P
VAR_EXTERNAL Go : BOOL; Done : BOOL; Held : BOOL; END_VAR
VAR
    t : TON := (PT := T#5S);
    s : SR := (Q1 := TRUE);
END_VAR
FBD
  t(IN := Go)
  s(S1 := Go, R := t.Q)
  Done := t.Q
  Held := s.Q1
END_FBD
END_PROGRAM`)
	if diags != nil {
		t.Fatal(diags)
	}
	tt, st := progTag(f, "t"), progTag(f, "s")
	if tt == nil || tt.DataType != "FBD_TIMER" || member(tt, "PRE") != "5000" {
		t.Errorf("t = %+v, want an FBD_TIMER with PRE 5000", tt)
	}
	if st == nil || st.DataType != "DOMINANT_SET" || member(st, "Out") != "1" {
		t.Errorf("s = %+v, want a DOMINANT_SET with Out 1", st)
	}
	for _, w := range onlySheet(t, f).Wires {
		if w.ToParam == "PRE" {
			t.Errorf("PRE is wired: a stored preset must stay in the backing tag")
		}
	}
}

// What Logix FBD cannot say is refused by name, never written another way.
func TestFBDRefusesWhatLogixComputesOtherwise(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{"Q := LIMIT(0.0, L, 10.0)", "Logix FBD has no LIMIT block"},
		{"Q := DIV(N, M)", "N is DINT, and Logix's DIV computes in REAL"},
		{"Q := GT(N, M)", "N is DINT, and Logix's GT computes in REAL"},
		{"Q := ABS(REAL_TO_DINT(L))", "Logix FBD has no ABS block"},
		{"Q := ADD(L, DINT_TO_REAL(REAL_TO_DINT(L)))", "Logix FBD converts only at a pin"},
	} {
		_, diags := writeFBD(t, `PROGRAM P
VAR_EXTERNAL L : REAL; N : DINT; M : DINT; Q : REAL; END_VAR
FBD
  `+c.body+`
END_FBD
END_PROGRAM`)
		found := false
		for _, d := range diags {
			if strings.Contains(d.Message, c.want) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: diags %v, want %q", c.body, diags, c.want)
		}
	}
}

// `naut check --target logix` and the editor run the FBD writer's rules
// on an .fbd program; a whole-program download of one is refused by name.
func TestFBDCheckAndProgramWrite(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL L : REAL; Q : REAL; END_VAR
FBD
  Q := LIMIT(0.0, L, 10.0)
END_FBD
END_PROGRAM`
	diags, err := writer.CheckProgram("p.fbd", src)
	if err != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "no LIMIT block") {
		t.Errorf("CheckProgram: %v %v, want the LIMIT refusal", diags, err)
	}
	if _, _, err := writer.WriteProgram("p.fbd", src, writer.Options{}); err == nil || !strings.Contains(err.Error(), "routine by routine") {
		t.Errorf("WriteProgram: %v, want the whole-program refusal", err)
	}
}

// A coil read back (a seal-in: Run := OR(Start, Run)) is a read of the
// tag, an IRef on a plain wire; a FeedbackWire is only for an output read
// before its block runs.
func TestFBDSealInReadsTheTag(t *testing.T) {
	f, diags := writeFBD(t, `PROGRAM P
VAR_EXTERNAL Start : BOOL; Stop : BOOL; Run : BOOL; END_VAR
FBD
  Run := AND(OR(Start, Run), NOT Stop)
END_FBD
END_PROGRAM`)
	if diags != nil {
		t.Fatal(diags)
	}
	sh := onlySheet(t, f)
	byID := map[string]l5x.FBDElement{}
	for _, el := range sh.Elements {
		byID[el.ID] = el
	}
	found := false
	for _, w := range sh.Wires {
		if from := byID[w.FromID]; from.Kind == "IRef" && from.Operand == "Run" {
			found = true
			if w.Feedback {
				t.Errorf("the read of Run is a FeedbackWire; Logix reads the tag on a plain wire")
			}
		}
	}
	if !found {
		t.Errorf("no IRef of Run feeds the OR")
	}
}

// The conversions the import writes for what Logix does at a pin are
// dropped: X_TO_Y into a coil or pin of type Y, a preset's
// TO_TIME(X_TO_DINT(x)). One to another type than the pin's is refused.
func TestFBDConversionsAtThePin(t *testing.T) {
	for _, body := range []string{
		"I := DINT_TO_INT(N)",
		"Q := DINT_TO_REAL(N)",
		"N := REAL_TO_DINT(L)",
		"t(IN := B, PT := TO_TIME(REAL_TO_DINT(L)))\n  B2 := t.Q",
		"Hi := GT(DINT_TO_REAL(N), L)",
	} {
		if _, diags := writeFBD(t, `PROGRAM P
VAR_EXTERNAL L : REAL; N : DINT; I : INT; Q : REAL; B : BOOL; B2 : BOOL; Hi : BOOL; END_VAR
VAR t : TON; END_VAR
FBD
  `+body+`
END_FBD
END_PROGRAM`); diags != nil {
			t.Errorf("%s: refused %v", body, diags)
		}
	}
	_, diags := writeFBD(t, `PROGRAM P
VAR_EXTERNAL N : DINT; I : INT; Q : REAL; END_VAR
FBD
  Q := INT_TO_DINT(I)
END_FBD
END_PROGRAM`)
	if len(diags) != 1 || !strings.Contains(diags[0].Message, "INT_TO_DINT into a REAL pin") {
		t.Errorf("INT_TO_DINT into a REAL coil: %v, want it refused", diags)
	}
}

// A new FBD_TIMER's data is Studio's whole data for one, L5K included:
// Studio ignores a Decorated list without the hidden members, and a new
// timer then starts with PRE 0 (Echo, 2026-12-06).
func TestFBDTimerDataIsStudiosWholeData(t *testing.T) {
	doc, diags, err := writer.WriteRoutine("main.fbd", `PROGRAM Line_Main
VAR_EXTERNAL
    Go : BOOL;
    Done : BOOL;
END_VAR
VAR
    t : TON := (PT := T#5S);
END_VAR
FBD
  t(IN := Go)
  Done := t.Q
END_FBD
END_PROGRAM`, writer.Options{Controller: "Plant", Program: "Line", Routine: "Main"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	s := string(doc)
	i := strings.Index(s, `<Tag Name="t"`)
	tag := s[i : i+strings.Index(s[i:], "</Tag>")]
	for _, want := range []string{
		`<![CDATA[[1,0,5000,0,0,0,0,0,0,4,0,0]]]>`,
		`<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"/>`,
		`<DataValueMember Name="Status" DataType="DINT" Radix="Hex" Value="16#0000_0000"/>`,
		`<DataValueMember Name="InstructFault" DataType="BOOL" Value="0"/>`,
		`<DataValueMember Name="PresetInv" DataType="BOOL" Value="0"/>`,
		`<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>`,
	} {
		if !strings.Contains(tag, want) {
			t.Errorf("t's data lacks %s:\n%s", want, tag)
		}
	}
}

// A controller-scope context tag of an FBD routine keeps the ExternalAccess
// and Radix its tag file carries (the logix: key), not Read/Write.
func TestFBDContextTagsKeepTheirLogixAttrs(t *testing.T) {
	doc, diags, err := writer.WriteRoutine("P.fbd", `PROGRAM P
VAR_EXTERNAL Go : BOOL; Done : BOOL; END_VAR
VAR
    t : TON := (PT := T#5S);
END_VAR
FBD
  t(IN := Go)
  Done := t.Q
END_FBD
END_PROGRAM`, writer.Options{Controller: "C", Program: "P", Routine: "Main",
		LogixAttrs: map[string]writer.TagAttrs{"Go": {ExternalAccess: "Read Only"}, "Done": {ExternalAccess: "None"}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	for _, want := range []string{
		`<Tag Name="Go" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read Only"`,
		`<Tag Name="Done" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="None"`,
	} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("the routine lacks %s\n%s", want, grepLines(string(doc), "Name=\"Go\"", "Name=\"Done\""))
		}
	}
}

func grepLines(doc string, subs ...string) string {
	var out []string
	for _, l := range strings.Split(doc, "\n") {
		for _, s := range subs {
			if strings.Contains(l, s) {
				out = append(out, l)
			}
		}
	}
	return strings.Join(out, "\n")
}

// A string's initial value is not written in an FBD program yet (#1842):
// refused by name, saying so, not as a missing block.
func TestFBDRefusesAStringInitialValue(t *testing.T) {
	_, diags := writeFBD(t, `PROGRAM P
VAR S : STRING := 'hi'; END_VAR
VAR_EXTERNAL A : BOOL; Q : BOOL; END_VAR
FBD
  Q := AND(A, A)
END_FBD
END_PROGRAM`)
	if len(diags) != 1 || !strings.Contains(diags[0].Message, "S: a string's initial value is not written in an FBD program yet (#1842)") {
		t.Errorf("diags %v, want S's string value refused as such", diags)
	}
}
