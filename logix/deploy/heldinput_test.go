package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/eip/codegen"
	"github.com/joyautomation/nautilus/eip/logix"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

const heldLib = `FUNCTION_BLOCK Hold
VAR_INPUT
  Run : BOOL;
  B : BOOL := TRUE;
  N : DINT := 4;
  R : REAL := 2.5;
  T : TIME := T#1500MS;
END_VAR
VAR_OUTPUT
  Q : BOOL;
  QB : BOOL;
  QN : DINT;
  QR : REAL;
  QT : DINT;
  Scans : DINT;
END_VAR
Q := Run;
QB := B;
QN := N;
QR := R;
QT := TIME_TO_DINT(T);
Scans := Scans + 1;
END_FUNCTION_BLOCK
`

// heldSource is a program whose z leaves every input out. decl and rungs
// are more of it.
func heldSource(decl, rungs string) string {
	return "PROGRAM Main\nVAR\n  z : Hold;\n  Y : BOOL;\n" + decl + "END_VAR\nLD\n  RUNG r_z (* leaves every input out *)\n    z:Hold() ( Y )\n" + rungs + "END_LD\nEND_PROGRAM\n"
}

const (
	newRung = "Hold(z,1,z.B,z.N,z.R,z.T)"
	oldRung = "Hold(z,1,0,0,0,0)" // what the writer wrote before #1977
	// What a controller that ran oldRung held afterwards, as a v38
	// controller's upload spelled it.
	staleData = `<Data Format="L5K">
<![CDATA[[23,0,0.00000000e+000,0,0,0.00000000e+000,0,21230737]]]>
</Data>
<Data Format="Decorated">
<Structure DataType="Hold">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="1"/>
<DataValueMember Name="Run" DataType="BOOL" Value="1"/>
<DataValueMember Name="B" DataType="BOOL" Value="0"/>
<DataValueMember Name="N" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="R" DataType="REAL" Radix="Float" Value="0.0"/>
<DataValueMember Name="T" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="Q" DataType="BOOL" Value="1"/>
<DataValueMember Name="QB" DataType="BOOL" Value="0"/>
<DataValueMember Name="QN" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="QR" DataType="REAL" Radix="Float" Value="0.0"/>
<DataValueMember Name="QT" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="Scans" DataType="DINT" Radix="Decimal" Value="21230737"/>
</Structure>
</Data>`
)

func heldTarget() Target {
	tgt := target()
	tgt.Libs = []string{heldLib}
	return tgt
}

func heldDoc(t *testing.T, src string) []byte {
	t.Helper()
	raw, diags, err := writer.Write(src, writer.Options{Controller: "DemoLine", Libs: []string{heldLib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	return raw
}

// heldEdit is doc with each old, new pair replaced, every old there.
func heldEdit(t *testing.T, doc []byte, pairs ...string) []byte {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if !bytes.Contains(doc, []byte(pairs[i])) {
			t.Fatalf("the document lacks %q", pairs[i])
		}
		doc = bytes.ReplaceAll(doc, []byte(pairs[i]), []byte(pairs[i+1]))
	}
	return doc
}

// staleController is the controller that ran src with the old rung for z:
// z holds the 0s the rung stored.
func staleController(t *testing.T, src string) []byte {
	t.Helper()
	doc := heldEdit(t, heldDoc(t, src), newRung, oldRung)
	spans, err := tagSpans(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range spans {
		if strings.HasSuffix(s.key, "/z") && len(s.data) > 0 {
			return slices.Concat(doc[:s.data[0].start], []byte(staleData), doc[s.data[len(s.data)-1].end:])
		}
	}
	t.Fatal("no data for z")
	return nil
}

// heldValues are the inputs of scope's z in doc, both its forms.
func heldValues(t *testing.T, doc []byte, scope string) string {
	t.Helper()
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := tagIn(t, f, scope, "z").Value.(map[string]any)
	return fmt.Sprint(m["B"], m["N"], m["R"], m["T"])
}

// The inputs an old rung's literal 0 set get the project's values (#1977):
// every scalar kind, in both forms of the data, and everything else of the
// instance is the controller's.
func TestDownloadReplacesAnOldRungsLiteral(t *testing.T) {
	src := heldSource("", "")
	gen, err := l5x.Parse(heldDoc(t, src))
	if err != nil {
		t.Fatal(err)
	}
	p, err := PlanValues(gen, staleController(t, src))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Main.z.B: 0 → 1: the running rung passes a literal 0 there, and the project's leaves the input at its own value",
		"Main.z.N: 0 → 4: the running rung passes a literal 0 there, and the project's leaves the input at its own value",
		"Main.z.R: 0.0 → 2.5: the running rung passes a literal 0.0 there, and the project's leaves the input at its own value",
		"Main.z.T: 0 → 1500: the running rung passes a literal 0 there, and the project's leaves the input at its own value",
	}
	if !slices.Equal(p.Inputs, want) || len(p.InputsKept) != 0 {
		t.Errorf("Inputs = %q\nInputsKept = %q", p.Inputs, p.InputsKept)
	}
	out, err := p.Apply(heldDoc(t, src))
	if err != nil {
		t.Fatal(err)
	}
	// B is bit 3 of the BOOL host: 23 with it set is 31.
	for _, w := range []string{"[31,4,2.50000000e+000,1500,0,0.00000000e+000,0,21230737]", `Name="Scans" DataType="DINT" Radix="Decimal" Value="21230737"`} {
		if !bytes.Contains(out, []byte(w)) {
			t.Errorf("the project sent lacks %s", w)
		}
	}
	if got := heldValues(t, out, "Main"); got != "true 4 2.5 1500" {
		t.Errorf("z = %s", got)
	}
}

// Each thing that makes it uncertain whose value it is keeps the
// controller's and names the input, with why.
func TestDownloadKeepsAnInputItIsNotSureOf(t *testing.T) {
	const second = "  RUNG r_two (* calls z again *)\n    z:Hold() ( Y )\n"
	st := heldSource("", "")
	for _, tc := range []struct {
		name, src string
		running   []string // old, new pairs in the controller's document
		project   []string // the same in the project's
		values    string   // what z ends with
		kept      string   // in the line of N, "" for none
	}{
		{"somebody's value", st,
			[]string{"[[23,0,", "[[23,7,", `Name="N" DataType="DINT" Radix="Decimal" Value="0"`, `Name="N" DataType="DINT" Radix="Decimal" Value="7"`},
			nil, "true 7 2.5 1500", "Main.z.N stays at the controller's 7, not the project's 4: the running rung passes a literal 0, so something else wrote it; write the value (Main_z.N in naut logix serve) to change it"},
		{"two calls, the same literal", heldSource("", second), nil, nil, "true 4 2.5 1500", ""},
		{"an earlier call with another literal", heldSource("", second),
			[]string{"<Rung Number=\"0\"", "<Rung Number=\"-1\" Type=\"N\"><Text><![CDATA[Hold(z,1,0,3,0,0);]]></Text></Rung><Rung Number=\"0\""},
			nil, "true 0 2.5 1500", "the running calls of the instance pass it different values (3, 0)"},
		{"a literal no number reads", st, []string{oldRung, "Hold(z,1,0,16#0,0,0)"}, nil, "true 0 2.5 1500", "passes a literal 16#0"},
		{"the instance passed whole", st, []string{oldRung + "XIC(z.Q)OTE(Y);", oldRung + "COP(z,z2,1);"}, nil, "false 0 0 0", "uses the instance other than in a ladder call of its own"},
		{"an alias of the instance", st, []string{`<Tag Name="Y"`, `<Tag Name="zz" TagType="Alias" AliasFor="z"/><Tag Name="Y"`}, nil, "false 0 0 0", "uses the instance other than in a ladder call of its own"},
		{"the project passes it whole", st, nil, []string{newRung + "XIC(z.Q)OTE(Y);", newRung + "COP(z,z2,1);"}, "false 0 0 0", "uses the instance other than in a ladder call of its own"},
		{"a value shown in hex", st, []string{`Name="N" DataType="DINT" Radix="Decimal" Value="0"`, `Name="N" DataType="DINT" Radix="Hex" Value="16#0000_0000"`}, nil, "true 0 2.5 1500", "its place in the controller's data is not certain"},
		{"a packed value that disagrees", st, []string{"[[23,0,", "[[23,1,"}, nil, "false 0 0 0", "its place in the controller's data is not certain"},
		// The running call has no operand for N and one for QN, so as many
		// as there are Inputs: no rung stored N's 0.
		{"an input a call leaves out and an output it passes", st, []string{
			`Name="N" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal" Required="true"`, `Name="N" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal" Required="false"`,
			`Name="QN" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="false"`, `Name="QN" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="true"`,
			oldRung, "Hold(z,1,0,0,0,seen)"}, nil, "true 0 2.5 1500", ""},
		// The running call stored N's 0; the project's has no operand for N.
		{"an input the project's call has no operand for", st, nil, []string{
			`Name="N" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal" Required="true"`, `Name="N" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal" Required="false"`,
			newRung, "Hold(z,1,z.B,z.R,z.T)"}, "true 4 2.5 1500", ""},
		{"a rung that does not parse", st, []string{oldRung + "XIC(z.Q)OTE(Y);", "NOP();" + oldRung + "XIC(z.Q)OTE(Y);"}, nil, "false 0 0 0", "what the running logic passes there does not read"},
		{"a call with another number of operands", st, []string{oldRung, "Hold(z,1,0,0,0)"}, nil, "false 0 0 0", "what the running logic passes there does not read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := heldEdit(t, heldDoc(t, tc.src), tc.project...)
			gen, err := l5x.Parse(doc)
			if err != nil {
				t.Fatal(err)
			}
			p, err := PlanValues(gen, heldEdit(t, staleController(t, tc.src), tc.running...))
			if err != nil {
				t.Fatal(err)
			}
			out, err := p.Apply(doc)
			if err != nil {
				t.Fatal(err)
			}
			if got := heldValues(t, out, "Main"); got != tc.values {
				t.Errorf("z = %s, want %s", got, tc.values)
			}
			lines := strings.Join(p.InputsKept, "\n")
			if (lines == "") != (tc.kept == "") || !strings.Contains(lines, tc.kept) || !strings.Contains(lines, "Main.z.N") && tc.kept != "" {
				t.Errorf("InputsKept = %q, want %q for N", p.InputsKept, tc.kept)
			}
		})
	}
}

// An operand's place in a call says whose it is: here outputs the call passes
// and an InOut stand ahead of the inputs, and the inputs get different
// literals. Taken for the wrong input, each would look like somebody's value.
func TestDownloadReadsALiteralAtItsOwnPlace(t *testing.T) {
	const lib = `TYPE Pair : STRUCT X : DINT; END_STRUCT END_TYPE
FUNCTION_BLOCK Mix
VAR_OUTPUT
  O1 : DINT; (* @logix required: true *)
END_VAR
VAR_INPUT
  I1 : DINT := 4;
  N : DINT := 5; (* @logix required: false *)
END_VAR
VAR_IN_OUT U : Pair; END_VAR
VAR_INPUT I2 : DINT := 6; END_VAR
VAR_OUTPUT
  O2 : DINT; (* @logix required: true *)
END_VAR
O1 := I1;
O2 := I2 + N;
U.X := N;
END_FUNCTION_BLOCK
`
	const src = "PROGRAM Main\nVAR\n  m : Mix;\n  u : Pair;\n  x1, x2 : DINT;\nEND_VAR\nLD\n  RUNG r (* call *)\n    m:Mix(O1 => x1, U := u, O2 => x2)\nEND_LD\nEND_PROGRAM\n"
	doc, diags, err := writer.Write(src, writer.Options{Controller: "DemoLine", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	project, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		i1, i2 int64
		want   string
	}{
		{11, 22, "I1:  I2: "}, // what the running rung stored: both are set
		{22, 11, "I1: the running rung passes a literal 11, so something else wrote it I2: the running rung passes a literal 22, so something else wrote it"},
	} {
		have, err := l5x.Parse(heldEdit(t, doc, "Mix(m,x1,m.I1,u,m.I2,x2)", "Mix(m,x1,11,u,22,x2)"))
		if err != nil {
			t.Fatal(err)
		}
		v := tagIn(t, have, "Main", "m").Value.(map[string]any)
		v["I1"], v["I2"] = c.i1, c.i2
		var got []string
		for _, h := range heldInputs(have, project) {
			got = append(got, h.param+": "+h.keep)
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("stored %d and %d: %q, want %q", c.i1, c.i2, s, c.want)
		}
	}
}

// rungs is a ladder body of these rungs.
func rungs(texts ...string) string {
	var b strings.Builder
	for i, s := range texts {
		fmt.Fprintf(&b, `<Rung Number="%d" Type="N"><Text><![CDATA[%s]]></Text></Rung>`, i, s)
	}
	return b.String()
}

// A 0 the old call may not have stored is somebody's value for all the
// download knows: the value is taken only where one call is certain to be
// scanned, true, on every scan.
func TestDownloadTakesALiteralOnlyFromACallScannedEveryScan(t *testing.T) {
	const (
		call = oldRung + "XIC(z.Q)OTE(Y);"
		main = `<Routine Name="MainRoutine" Type="RLL">`
		body = main + "\n<RLLContent>\n"
	)
	// sub puts the call's routine under a main routine of these rungs.
	sub := func(texts ...string) []string {
		return []string{main, main + "<RLLContent>" + rungs(texts...) + `</RLLContent></Routine><Routine Name="Sub" Type="RLL">`}
	}
	ahead := func(texts ...string) []string { return []string{body, body + rungs(texts...)} }
	for _, tc := range []struct {
		name    string
		running []string
		taken   bool
	}{
		{"first on its rung, in the main routine", nil, true},
		{"after other rungs", ahead("XIC(Y)OTE(Y);"), true},
		{"in a periodic task", []string{`Type="CONTINUOUS"`, `Type="PERIODIC" Rate="100"`}, true},
		{"in a routine the main routine calls first on a rung", sub("XIC(Y)OTE(Y);", "JSR(Sub,0);"), true},
		{"one certain call of two", ahead("XIC(Y)" + call), true},
		{"one certain call of two, the first", []string{call + "]]>", call + `]]></Text></Rung><Rung Number="1" Type="N"><Text><![CDATA[XIC(Y)` + call + "]]>"}, true},

		{"a contact ahead of it", []string{call, "XIC(Y)" + call}, false},
		{"in a branch", []string{call, "[" + oldRung + ",XIC(Y)]OTE(Y);"}, false},
		{"a jump in its routine", ahead("XIC(Y)JMP(skip);"), false},
		{"a jump in lower case", ahead("XIC(Y)jmp(skip);"), false},
		{"a TND in its routine", ahead("XIC(Y)TND();"), false},
		{"an MCR in its routine", ahead("XIC(Y)MCR();"), false},
		{"a RET in its routine", ahead("XIC(Y)RET();"), false},
		{"an AFI in its routine", ahead("AFI()OTE(Y);"), false},
		{"a jump in a branch", ahead("[XIC(Y)JMP(skip),XIO(Y)]OTE(Y);"), false},
		{"another rung that does not parse", ahead("XIC(Y;"), false},
		{"an edit not yet assembled", []string{`<Rung Number="0" Type="N">`, `<Rung Number="0" Type="I">`}, false},
		{"a routine with two bodies", []string{body, main + `<RLLContent OnlineEditType="Original">` + rungs("XIC(Y)"+call) + `</RLLContent><RLLContent OnlineEditType="TestEdits">`}, false},
		{"in a routine nothing calls", sub("XIC(Y)OTE(Y);"), false},
		{"in a routine a tag has the name of", sub("XIC(Sub)OTE(Y);"), false},
		{"in a routine another one is called instead of", sub("JSR(Other,0);"), false},
		{"in a routine called on a condition", sub("XIC(Y)JSR(Sub,0);"), false},
		{"in a routine called from a branch", sub("[JSR(Sub,0),XIC(Y)];"), false},
		{"in a routine called after a jump", sub("XIC(Y)JMP(skip);", "JSR(Sub,0);"), false},
		{"a jump in the called routine", append(sub("JSR(Sub,0);"), call+"]]>", "XIC(Y)JMP(skip);]]></Text></Rung><Rung Number=\"1\" Type=\"N\"><Text><![CDATA["+call+"]]>"), false},
		{"a main routine that is not ladder", []string{main, `<Routine Name="MainRoutine" Type="ST"><STContent></STContent></Routine><Routine Name="Sub" Type="RLL">`}, false},
		{"a program with no main routine", []string{`MainRoutineName="MainRoutine"`, `MainRoutineName=""`}, false},
		{"a program that is not scheduled", []string{`<ScheduledProgram Name="Main"/>`, ""}, false},
		{"another program scheduled", []string{`<ScheduledProgram Name="Main"/>`, `<ScheduledProgram Name="Other"/>`}, false},
		{"a disabled program", []string{`Disabled="false" UseAsFolder`, `Disabled="true" UseAsFolder`}, false},
		{"an inhibited task", []string{`InhibitTask="false"`, `InhibitTask="true"`}, false},
		{"an event task", []string{`Type="CONTINUOUS"`, `Type="EVENT"`}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := heldSource("", "")
			doc := heldDoc(t, src)
			gen, err := l5x.Parse(doc)
			if err != nil {
				t.Fatal(err)
			}
			p, err := PlanValues(gen, heldEdit(t, staleController(t, src), tc.running...))
			if err != nil {
				t.Fatal(err)
			}
			out, err := p.Apply(doc)
			if err != nil {
				t.Fatal(err)
			}
			want, kept := "true 4 2.5 1500", 0
			if !tc.taken {
				want, kept = "false 0 0 0", 4
			}
			if got := heldValues(t, out, "Main"); got != want || len(p.InputsKept) != kept || len(p.Inputs) != 4-kept {
				t.Errorf("z = %s, want %s; Inputs = %q, InputsKept = %q", got, want, p.Inputs, p.InputsKept)
			}
			for _, l := range p.InputsKept {
				if !strings.Contains(l, ": the running call may not be scanned every scan; write the value (Main_z.") {
					t.Errorf("kept with %q", l)
				}
			}
		})
	}
}

// An input the running rung passes a tag, or already its own parameter, or
// the project's rung binds, is the program's as before: kept, no line.
func TestDownloadLeavesOtherInputsAlone(t *testing.T) {
	src := heldSource("  X : DINT;\n", "")
	for name, tc := range map[string]struct{ running, project string }{
		"a tag":                  {"Hold(z,1,z.B,X,z.R,z.T)", newRung},
		"its own parameter":      {newRung, newRung},
		"the project's literals": {oldRung, "Hold(z,1,0,0,0,0)"},
	} {
		t.Run(name, func(t *testing.T) {
			gen, err := l5x.Parse(heldEdit(t, heldDoc(t, src), newRung, tc.project))
			if err != nil {
				t.Fatal(err)
			}
			p, err := PlanValues(gen, heldEdit(t, staleController(t, src), oldRung, tc.running))
			if err != nil || len(p.Inputs)+len(p.InputsKept) != 0 {
				t.Errorf("err = %v, Inputs = %q, InputsKept = %q", err, p.Inputs, p.InputsKept)
			}
		})
	}
}

// A parameter retyped since is not the value the rung wrote: the download
// resets the instance whole, as before, and a write that resets nothing
// names it.
func TestARetypedInputIsNotTaken(t *testing.T) {
	src := heldSource("", "")
	gen, err := l5x.Parse(heldDoc(t, src))
	if err != nil {
		t.Fatal(err)
	}
	run := heldEdit(t, staleController(t, src), `<Parameter Name="N" TagType="Base" DataType="DINT"`, `<Parameter Name="N" TagType="Base" DataType="INT"`)
	have, err := l5x.Parse(run)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, h := range heldInputs(have, gen) {
		if h.param == "N" {
			found = h.keep == "its type changed, INT → DINT"
		} else if h.keep != "" {
			t.Errorf("%s: %s", h.param, h.keep)
		}
	}
	if !found {
		t.Error("N's changed type does not keep its value")
	}
	p, err := PlanValues(gen, run)
	if err != nil || len(p.Inputs)+len(p.InputsKept) != 0 || len(p.Reset) != 1 {
		t.Errorf("err = %v, plan = %s", err, p.Summary())
	}
}

// A program's own z is not the controller's: its calls say nothing about
// the controller tag of that name.
func TestACallOfAnotherProgramsTagIsNotCounted(t *testing.T) {
	ctl := func(doc []byte, calls string) *l5x.File {
		f, err := l5x.Parse(doc)
		if err != nil {
			t.Fatal(err)
		}
		z := *tagIn(t, f, "Main", "z")
		z.Scope = ""
		f.Controller.Tags = append(f.Controller.Tags, &z)
		f.Controller.Programs = append(f.Controller.Programs, &l5x.Program{Name: "Other", Routines: []*l5x.Routine{{Name: "MainRoutine", Type: "RLL", Rungs: []l5x.Rung{{Text: calls + ";"}}}}})
		return f
	}
	src := heldSource("", "")
	have, want := ctl(staleController(t, src), "Hold(z,1,0,9,0,0)"), ctl(heldDoc(t, src), newRung)
	for _, h := range heldInputs(have, want) {
		if h.param != "N" {
			continue
		}
		if wantKeep := map[string]string{"/z": "the running rung passes a literal 9, so something else wrote it", "main/z": ""}[h.key]; h.keep != wantKeep {
			t.Errorf("%s: keep = %q, want %q", h.key, h.keep, wantKeep)
		}
	}
}

// The line gives the name naut logix serve takes for the input, in the
// controller's own spelling: each case's name is looked up in what serve
// generates from the same tags. Two tags serve has to tell apart by a number
// get none, or the line could name the other one.
func TestAHeldInputIsNamedAsServeNamesIt(t *testing.T) {
	src := heldSource("", "")
	gen, err := l5x.Parse(heldDoc(t, src))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, prog, tag, other, want string
	}{
		{"a program's tag", "Main", "z", "", "Main_z"},
		{"spelled otherwise on the controller", "MAIN", "Z", "", "MAIN_Z"},
		{"underscores serve folds", "Main", "z", "Main__y", "Main_z"},
		{"another tag with that name", "Main", "z", "Main__z", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			have, err := l5x.Parse(staleController(t, src))
			if err != nil {
				t.Fatal(err)
			}
			z := tagIn(t, have, "Main", "z")
			have.Controller.Programs[0].Name, z.Scope, z.Name = tc.prog, tc.prog, tc.tag
			dint, _ := logix.TypeByName("DINT")
			syms := []logix.Symbol{{Name: "Program:" + tc.prog + "." + tc.tag, Type: dint.Code}}
			if tc.other != "" {
				have.Controller.Tags = append(have.Controller.Tags, &l5x.Tag{Name: tc.other, DataType: "DINT"})
				syms = append(syms, logix.Symbol{Name: tc.other, Type: dint.Code})
			}
			serve, err := codegen.Generate(&logix.BrowseResult{Symbols: syms}, codegen.Options{})
			if err != nil {
				t.Fatal(err)
			}
			hs := heldInputs(have, gen)
			if len(hs) != 4 {
				t.Fatalf("held = %+v", hs)
			}
			for _, h := range hs {
				want := "write the value"
				if tc.want != "" {
					want += " (" + tc.want + "." + h.param + " in naut logix serve)"
				}
				if got := h.write(); got != want {
					t.Errorf("write = %q, want %q", got, want)
				}
			}
			if tc.want != "" && !slices.ContainsFunc(serve.Manifest.Tags, func(b eip.TagBinding) bool { return b.Name == tc.want && b.Device == syms[0].Name }) {
				t.Errorf("serve names the tags %+v, not %s", serve.Manifest.Tags, tc.want)
			}
		})
	}
}

func heldDownload(t *testing.T, f *fakeAgent, o Options, src string) (*Report, error) {
	t.Helper()
	o.Target, o.Mode, o.ByFlags, o.ProgramMode, o.Confirm = heldTarget(), Download, Typed, true, "DemoLine"
	return Run(context.Background(), src, o)
}

// End to end: the plan says it, the controller ends with the project's
// values, and the verify reads them back before Run. A rung that writes the
// input too (here MOV) changes none of it: no rung runs before the verify.
func TestDownloadSetsTheInputAndReadsItBack(t *testing.T) {
	src := strings.Replace(heldSource("  X : DINT := 77;\n", ""), "  RUNG r_z", "  RUNG r_mov (* @logix verbatim text: 'MOV(X,z.N);', operands: 'X, z', reason: 'a MOV ends the rung' *)\n  RUNG r_z", 1)
	f, c := newFakeAgent(t, staleController(t, src))
	var log strings.Builder
	o := Options{Client: c, RunAfter: true, Log: func(format string, a ...any) { fmt.Fprintf(&log, format+"\n", a...) }}
	rep, err := heldDownload(t, f, o, src)
	if err != nil || !rep.Verified {
		t.Fatalf("err = %v, report = %+v", err, rep)
	}
	if got := heldValues(t, f.running, "Main"); got != "true 4 2.5 1500" {
		t.Errorf("z = %s", got)
	}
	if !strings.Contains(log.String(), "    set to the project's value: Main.z.N: 0 → 4: ") {
		t.Errorf("the plan does not say it:\n%s", log.String())
	}
	// The verify's upload, then Run.
	up, run := -1, -1
	for i, call := range f.calls {
		if strings.HasSuffix(call, "/upload-to-new") {
			up = i
		}
		if strings.HasPrefix(call, "POST ") && strings.HasSuffix(call, "/mode") {
			run = i
		}
	}
	if up < 0 || run < up || f.mode != "Run" {
		t.Errorf("the last upload is call %d and the last mode change %d, mode %s: want the read-back before Run", up, run, f.mode)
	}

	// A controller that does not hold it is not verified, also when the
	// project keeps definitions, whose read-back is another.
	for _, defs := range []*writer.Carried{nil, kept()} {
		f, c = newFakeAgent(t, staleController(t, src))
		f.readBack = func(doc []byte) []byte {
			return heldEdit(t, doc, `Name="N" DataType="DINT" Radix="Decimal" Value="4"`, `Name="N" DataType="DINT" Radix="Decimal" Value="0"`)
		}
		o := Options{Client: c, Target: heldTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, RunAfter: true, Confirm: "DemoLine"}
		o.Target.Definitions = defs
		var ve *VerifyError
		rep, err = Run(context.Background(), src, o)
		if !errors.As(err, &ve) || rep.Verified || !slices.Equal(ve.Diffs, []string{"Main.z.N: 4 was sent, and the controller does not hold it"}) {
			t.Errorf("kept definitions %t: a value that did not take: err = %v", defs != nil, err)
		}
	}

	// Nor one whose upload after lacks the instance.
	p := &ValuePlan{held: []heldInput{{key: "main/z", label: "Main.z.N", param: "N", want: "4"}}}
	after, err := l5x.Parse(heldEdit(t, heldDoc(t, heldSource("", "")), `<Tag Name="z"`, `<Tag Name="y2"`))
	if got := p.heldUnset(after); err != nil || len(got) != 1 {
		t.Errorf("err = %v, a missing instance reads back as %q", err, got)
	}
}

// The plan token covers a value the download replaces: one written since
// the plan refuses. A value that stays is in no token, so one that moves
// on its own never stales a plan.
func TestPlanTokenCoversAnInputTheDownloadSets(t *testing.T) {
	src := heldSource("", "")
	stale := staleController(t, src)
	tuned := func(v string) []byte {
		return heldEdit(t, stale, "[[23,0,", "[[23,"+v+",", `Name="N" DataType="DINT" Radix="Decimal" Value="0"`, `Name="N" DataType="DINT" Radix="Decimal" Value="`+v+`"`)
	}
	f, c := newFakeAgent(t, stale)
	token := func(doc []byte) string {
		f.running = doc
		return buildPlan(t, f, c, src, Options{Target: heldTarget(), ProgramMode: true}).Token
	}
	base, seven, eight := token(stale), token(tuned("7")), token(tuned("8"))
	if base == seven {
		t.Error("N was set on the controller since the plan and the token did not change")
	}
	if seven != eight {
		t.Error("a value the download keeps moved and the token changed")
	}
	if token(stale) != base {
		t.Error("the same controller gave another token")
	}
	f.running = tuned("7")
	if _, err := heldDownload(t, f, Options{Client: c, Plan: base}, src); err == nil {
		t.Error("the stale plan was accepted")
	}
	if !bytes.Equal(f.running, tuned("7")) {
		t.Error("the refused download changed the controller")
	}
}

// --reset-values sends every project value: no input is singled out.
func TestResetValuesSinglesOutNoInput(t *testing.T) {
	src := heldSource("", "")
	f, c := newFakeAgent(t, staleController(t, src))
	// The plan's token goes with the download: it names no input either.
	plan := buildPlan(t, f, c, src, Options{Target: heldTarget(), ProgramMode: true, ResetValues: true})
	rep, err := heldDownload(t, f, Options{Client: c, ResetValues: true, Plan: plan.Token}, src)
	if err != nil || rep.Values != nil || heldValues(t, f.running, "Main") != "true 4 2.5 1500" {
		t.Errorf("err = %v, values = %+v", err, rep.Values)
	}
}

func staysLines(ws []string) (out []string) {
	for _, w := range ws {
		if strings.Contains(w, "stays at the controller's") {
			out = append(out, w)
		}
	}
	return out
}

const nStays = "Main.z.N stays at the controller's 0, not the project's 4: the running rung passes a literal there, the new one leaves the input at its own value, and an online edit writes no tag data (and a later download keeps the value too): write the value (Main_z.N in naut logix serve), or download instead of editing online"

// nStayed is nStays once the edit was sent.
const nStayed = "Main.z.N stays at the controller's 0, not the project's 4: the running rung passes a literal there, the new one leaves the input at its own value, and an online edit writes no tag data: write the value (Main_z.N in naut logix serve); a download no longer sets it"

// An online edit names each input and sends no tag data.
func TestOnlineEditNamesAnInputItLeaves(t *testing.T) {
	src := heldSource("", "")
	stale := staleController(t, src)
	f, c := newFakeAgent(t, stale)
	rep, err := Run(context.Background(), src, Options{Client: c, Target: heldTarget(), Mode: Online, Writes: WritesAllowed})
	if err != nil || rep.Applied != Online {
		t.Fatalf("err = %v, report = %+v", err, rep)
	}
	if got := staysLines(rep.Warnings); len(got) != 4 || got[1] != nStayed {
		t.Errorf("warnings = %q", got)
	}
	for name, doc := range f.files {
		if strings.HasSuffix(name, ".rungs.L5X") && checkOnlineData(doc) != nil {
			t.Errorf("%s carries tag data", name)
		}
	}

	// An edit that is refused writes nothing, so it names nothing.
	f, c = newFakeAgent(t, stale)
	rep, err = Run(context.Background(), heldSource("  Extra : DINT;\n", ""), Options{Client: c, Target: heldTarget(), Mode: Online, Writes: WritesAllowed})
	if err == nil || len(staysLines(rep.Warnings)) != 0 {
		t.Errorf("err = %v, warnings = %q", err, rep.Warnings)
	}
}

// A session says it with the edit that replaces the old rung, once: after
// it the running rung passes no literal.
func TestSessionNamesAnInputOnce(t *testing.T) {
	src := heldSource("", "")
	f, c := newFakeAgent(t, staleController(t, src))
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: heldTarget()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	rep, err := s.Edit(context.Background(), src)
	if err != nil || rep.Applied != Online || !rep.Verified {
		t.Fatalf("err = %v, report = %+v", err, rep)
	}
	if got := staysLines(rep.Warnings); len(got) != 4 || got[1] != nStayed {
		t.Errorf("warnings = %q", got)
	}
	rep, err = s.Edit(context.Background(), heldSource("", "  RUNG r_more (* another rung *)\n    Y ( Y )\n"))
	if err != nil || rep.Applied != Online || !rep.Verified {
		t.Fatalf("the second edit: err = %v, report = %+v", err, rep)
	}
	if got := staysLines(rep.Warnings); len(got) != 0 {
		t.Errorf("the second edit says it again: %q", got)
	}
}

// A write of a recorded project leaves the controller's tag data, so both
// kinds name each input and say how to set it; neither sends a value.
func TestRecordedProjectWritesNameAnInputTheyLeave(t *testing.T) {
	src := heldSource("", "")
	up, project := staleController(t, src), heldDoc(t, src)
	before, err := l5x.Parse(up)
	if err != nil {
		t.Fatal(err)
	}
	b := NewBase()
	sums, err := diff.Fingerprints(up)
	if err != nil {
		t.Fatal(err)
	}
	s := sums["main/mainroutine"].Sum
	b.Routines["Main/MainRoutine"] = BaseRoutine{Controller: s, Project: s}
	onto := func(raw []byte) (*OntoPlan, error) {
		return PlanOnto(OntoInput{Upload: raw, Pieces: []diff.Piece{{XML: project}}, Base: b, Online: true})
	}

	e := ProjectEdit{
		Plan:      func(raw []byte, _ *l5x.File, _ string) (*OntoPlan, error) { return onto(raw) },
		Generated: func(string) bool { return false },
		Source: func(string, *l5x.File) (string, Target, error) {
			tgt := heldTarget()
			tgt.Program, tgt.Routine = "Main", "MainRoutine"
			return src, tgt, nil
		},
	}
	pe, err := e.prepare(&Report{}, before, up)
	if err != nil {
		t.Fatal(err)
	}
	if got := staysLines(pe.edit.warnings); len(got) != 4 || got[1] != nStays {
		t.Errorf("the online edit's warnings = %q", got)
	}
	if got := heldValues(t, pe.expected, "Main"); got != "false 0 0 0" {
		t.Errorf("the online edit expects z = %s", got)
	}

	f, c := newFakeAgent(t, up)
	o := f.checked(Options{Client: c, Target: heldTarget(), Mode: BuildOnly})
	rep, err := RunProjectDownload(context.Background(), o, ProjectDownload{Plan: func(raw []byte, _ *l5x.File) (*OntoPlan, error) { return onto(raw) }})
	if err != nil || rep.Plan == nil {
		t.Fatalf("the download's plan: %v", err)
	}
	got := staysLines(rep.Plan.Notes)
	if want := "Main.z.N stays at the controller's 0, not the project's 4: the running rung passes a literal there, the new one leaves the input at its own value, and such a download keeps every tag's value: write the value (Main_z.N in naut logix serve) to change it"; len(got) != 4 || got[1] != want {
		t.Errorf("the download's notes = %q", got)
	}
	// A routine the write does not replace says nothing.
	p, err := onto(up)
	if err != nil {
		t.Fatal(err)
	}
	p.bodies = nil
	if got := p.heldStays("%s"); len(got) != 0 {
		t.Errorf("a routine that is not sent: %q", got)
	}
}

// The line is about an edit that went: one the SDK refused changed no rung
// and says nothing, and one that may have gone says it.
func TestAnEditThatMayHaveGoneNamesTheInputs(t *testing.T) {
	src := heldSource("", "")
	for _, tc := range []struct {
		fails string
		lines int
	}{{"refuse", 0}, {"fatal", 4}} {
		f, c := newFakeAgent(t, staleController(t, src))
		f.importFails = tc.fails
		rep, err := Run(context.Background(), src, Options{Client: c, Target: heldTarget(), Mode: Online, Writes: WritesAllowed})
		if got := staysLines(rep.Warnings); err == nil || len(got) != tc.lines {
			t.Errorf("%s: err = %v, warnings = %q", tc.fails, err, got)
		}
		f, c = newFakeAgent(t, staleController(t, src))
		s, err := connect(context.Background(), f.checked(Options{Client: c, Target: heldTarget()}))
		if err != nil {
			t.Fatal(err)
		}
		f.importFails = tc.fails
		rep, err = s.Edit(context.Background(), src)
		if got := staysLines(rep.Warnings); err == nil || len(got) != tc.lines {
			t.Errorf("%s, in a session: err = %v, warnings = %q", tc.fails, err, got)
		}
		s.Close(context.Background())
	}
}
