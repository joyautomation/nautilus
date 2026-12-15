package importer

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/writer"
	"github.com/joyautomation/nautilus/runtime"
)

// The Logix string instructions an ST Add-On Instruction calls in
// procedure form (#1842) import as IEC functions in assignment form and
// write back as the instructions they were: testdata/strings.L5X imported,
// written, and compared with the original. The logic is the same but for
// one known, noted difference: SIZE of a fixed array imports as its
// length, a literal, and is written back as that literal.

func stringsFixture(t *testing.T) (*l5x.File, *Project) {
	t.Helper()
	orig, err := l5x.ParseFile(filepath.Join("testdata", "strings.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(orig, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return orig, p
}

func TestStringInstructionsImport(t *testing.T) {
	_, p := stringsFixture(t)
	fb := string(p.Files["lib/Reporter.st"])
	// Every line where the export has it, so check's line numbers and the
	// report's agree with the export's.
	want := []string{
		"ENO := TRUE; Buf := CONCAT(Prefix, Sep);", // the generated preset shares the first line
		"Num := DINT_TO_STRING(Count);",
		"Field := CONCAT(Num, Num);",
		"Parsed := STRING_TO_DINT(Field);",
		"Small := STRING_TO_INT(Box.slots[0].tag);",
		"Ratio := STRING_TO_REAL(Num);",
		"Slots := 4;",
		"if LEN(Prefix) > 0 and Box.slots[1].tag = Buf then",
		"\tBox.slots[1].value := REAL_TO_DINT(Level * 1000);",
		"\tScaled := REAL_TO_DINT(Level * 2);",
		"\tReady := TRUE;",
		"else",
		"\tReady := FALSE;",
		"end_if;",
	}
	body := fb[strings.Index(fb, "END_VAR\n\n")+len("END_VAR\n\n"):]
	body = strings.TrimSuffix(body, "END_FUNCTION_BLOCK\n")
	if got := strings.Split(strings.TrimRight(body, "\n"), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Reporter's body:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, decl := range []string{"    Prefix : STRING;\n", "    Sep : STRING12;\n", "    Buf : STRING;\n", "    Field : STRING12;\n"} {
		if !strings.Contains(fb, decl) {
			t.Errorf("Reporter lacks %q:\n%s", decl, fb)
		}
	}
	if want := "  STRING12 : STRING; (* @logix STRING 12 *)\n"; !strings.Contains(string(p.Files["lib/logix_types.st"]), want) {
		t.Errorf("logix_types.st lacks %q:\n%s", want, p.Files["lib/logix_types.st"])
	}
	// What is not measured is noted, once per instruction and type.
	notes := map[string]int{}
	for _, n := range p.Notes {
		s := n.String()
		for _, k := range []string{"CONCAT is written", "DTOS is written", "STOD is written", "STOR is written", "SIZE of a fixed array", "STRING12: a string type of length 12", "st-string-refused"} {
			if strings.Contains(s, k) {
				notes[k]++
			}
		}
		if strings.Contains(s, "st-string:") && !strings.Contains(s, "not measured on a controller and not checked against Rockwell's published reference (#1842)") {
			t.Errorf("note does not say it is not measured: %s", s)
		}
	}
	for _, k := range []string{"CONCAT is written", "DTOS is written", "STOD is written", "STOR is written", "SIZE of a fixed array", "STRING12: a string type of length 12"} {
		if notes[k] != 1 {
			t.Errorf("%d notes %q, want 1; notes:\n%v", notes[k], k, p.Notes)
		}
	}
	if notes["st-string-refused"] != 0 || strings.Contains(fb, "NOT deployable") {
		t.Errorf("the routine is refused: %v", p.Notes)
	}
}

func TestStringInstructionsRoundTrip(t *testing.T) {
	orig, p := stringsFixture(t)
	var warns []string
	out, diags, err := writer.Write(string(p.Files["Report.ld"]), writer.Options{
		Controller: orig.Controller.Name, Routine: "Main", Libs: libsOf(p),
		Warn: func(s string) { warns = append(warns, s) },
	})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer refused: %v %v", err, diags)
	}
	back, err := l5x.Parse(out)
	if err != nil {
		t.Fatalf("written export does not parse: %v", err)
	}
	// Tags, the AOI's parameters (type and usage) and locals: the same.
	// The ST body is compared below, normalised.
	diff := l5x.LogicDiff(l5x.LogicOf(orig), l5x.LogicOf(back))
	if len(diff) != 1 || diff[0] != "routine AOI:Reporter/Logic: ST body differs" {
		t.Errorf("logic differences: %q", diff)
	}
	a, b := stLogic(t, orig, "Reporter"), stLogic(t, back, "Reporter")
	known := map[string]string{"SIZE(BOX.SLOTS, 0, SLOTS);": "SLOTS := 4;"}
	if len(a) != len(b) {
		t.Fatalf("statements: %d in the export, %d written back:\n%s\n--\n%s", len(a), len(b), strings.Join(a, "\n"), strings.Join(b, "\n"))
	}
	for i := range a {
		if a[i] != b[i] && known[a[i]] != b[i] {
			t.Errorf("statement %d:\n export %s\n back   %s", i, a[i], b[i])
		}
	}
	// The string type goes back as it was.
	var found bool
	for _, d := range back.Controller.DataTypes {
		if d.Name == "STRING12" {
			n, ok := l5x.StringLength(d)
			found = ok && n == 12
		}
	}
	if !found {
		t.Errorf("STRING12 is not written back as a string type of length 12: %+v", back.Controller.DataTypes)
	}
	// Each instruction warns once that its edge behaviour is not measured.
	for _, ins := range []string{"CONCAT", "DTOS", "STOD", "STOR"} {
		n := 0
		for _, w := range warns {
			if strings.HasPrefix(w, "block Reporter, line ") && strings.Contains(w, " of its source: "+ins+": ") && strings.HasSuffix(w, "[logix/string-unmeasured]") {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d %s warnings, want 1: %q", n, ins, warns)
		}
	}
}

// stLogic is an AOI's ST routine as canonical statements, one per line:
// names upper case, every operation in brackets, so two spellings of the
// same logic compare equal and a different operand, order or operator
// does not.
func stLogic(t *testing.T, f *l5x.File, aoi string) []string {
	t.Helper()
	for _, a := range f.Controller.AOIs {
		if !strings.EqualFold(a.Name, aoi) {
			continue
		}
		for _, r := range a.Routines {
			prog, err := st.Parse("PROGRAM P\n" + r.Text + "\nEND_PROGRAM\n")
			if err != nil {
				t.Fatalf("%s's routine does not parse: %v\n%s", aoi, err, r.Text)
			}
			var out []string
			canonStmts(prog.Statements, "", &out)
			return out
		}
	}
	t.Fatalf("no AOI %s", aoi)
	return nil
}

func canonStmts(ss []st.Statement, indent string, out *[]string) {
	for _, s := range ss {
		switch v := s.(type) {
		case *st.AssignStmt:
			target := strings.ToUpper(v.Target)
			if v.TargetExpr != nil {
				target = canonExpr(v.TargetExpr)
			}
			*out = append(*out, indent+target+" := "+canonExpr(v.Value)+";")
		case *st.CallStmt:
			*out = append(*out, indent+canonExpr(v.Call)+";")
		case *st.IfStmt:
			*out = append(*out, indent+"IF "+canonExpr(v.Condition))
			canonStmts(v.Then, indent+"  ", out)
			for _, e := range v.ElsIfs {
				*out = append(*out, indent+"ELSIF "+canonExpr(e.Condition))
				canonStmts(e.Body, indent+"  ", out)
			}
			if len(v.Else) > 0 {
				*out = append(*out, indent+"ELSE")
				canonStmts(v.Else, indent+"  ", out)
			}
			*out = append(*out, indent+"END_IF")
		default:
			*out = append(*out, fmt.Sprintf("%s%T", indent, s))
		}
	}
}

func canonExpr(e st.Expression) string {
	switch v := e.(type) {
	case *st.NumberLit:
		return v.Value
	case *st.BoolLit:
		if v.Value {
			return "1"
		}
		return "0"
	case *st.IdentExpr:
		return strings.ToUpper(v.Name)
	case *st.MemberExpr:
		return canonExpr(v.Object) + "." + strings.ToUpper(v.Member)
	case *st.IndexExpr:
		var ix []string
		for _, i := range v.Indices {
			ix = append(ix, canonExpr(i))
		}
		return canonExpr(v.Array) + "[" + strings.Join(ix, ",") + "]"
	case *st.BinaryExpr:
		return "(" + canonExpr(v.Left) + " " + strings.ToUpper(v.Op) + " " + canonExpr(v.Right) + ")"
	case *st.UnaryExpr:
		return "(" + strings.ToUpper(v.Op) + " " + canonExpr(v.Operand) + ")"
	case *st.CallExpr:
		var args []string
		for _, a := range v.Args {
			args = append(args, canonExpr(a))
		}
		return strings.ToUpper(v.Name) + "(" + strings.Join(args, ", ") + ")"
	}
	return fmt.Sprintf("%T", e)
}

// The literals 1 and 0 stored into a BOOL import as TRUE and FALSE, which
// the writer writes back as 1 and 0 (TestStringInstructionsRoundTrip);
// any other integer, or an expression, stays as written, for naut check
// to refuse as before.
func TestBoolLiteralStoreOnlyZeroAndOne(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"Ready := 1;", "Ready := TRUE;"},
		{"Ready := 0;", "Ready := FALSE;"},
		{"Ready := 2;", "Ready := 2;"},
		{"Ready := Count;", "Ready := Count;"},
		{"Ready := 16#1;", "Ready := 16#1;"},
	} {
		p := mustImport(t, []byte(stringsWithBody(t, c.line)))
		if fb := string(p.Files["lib/Reporter.st"]); !strings.Contains(fb, c.want+"\n") {
			t.Errorf("%s imports as\n%s\nwant %s", c.line, fb, c.want)
		}
	}
}

// stringsWithBody is the fixture with Reporter's ST routine replaced.
func stringsWithBody(t *testing.T, lines ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "strings.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	i, j := strings.Index(s, `<Line Number="0">`), strings.Index(s, "</STContent>")
	var b strings.Builder
	for n, l := range lines {
		fmt.Fprintf(&b, "<Line Number=\"%d\"><![CDATA[%s]]></Line>\n", n, l)
	}
	return s[:i] + b.String() + s[j:]
}

// What has no IEC form yet is refused by name: the routine is incomplete,
// its file says so, and the note says why. Nothing is carried as
// something else.
func TestStringInstructionRefusals(t *testing.T) {
	for _, c := range []struct{ line, why string }{
		{"MID(Prefix, 2, 1, Buf);", "MID: not mapped until measured on a controller (#1842)"},
		{"INSERT(Prefix, Sep, 2, Buf);", "INSERT: not mapped until measured"},
		{"DELETE(Prefix, 2, 1, Buf);", "DELETE: not mapped until measured"},
		{"FIND(Prefix, Sep, 1, Parsed);", "FIND: not mapped until measured"},
		{"RTOS(Level, Buf);", "RTOS: not mapped until measured"},
		{"UPPER(Prefix, Buf);", "UPPER: IEC 61131-3 has no upper-case function"},
		{"LOWER(Prefix, Buf);", "LOWER: IEC 61131-3 has no lower-case function"},
		{"if STOD(Buf, Parsed) then Ready := 1; end_if;", "STOD is a Logix instruction, called as a statement of its own"},
		{"DTOS(Level, Buf);", "the operand Level is not a DINT"},
		{"STOR(Buf, Parsed);", "the destination Parsed is not a REAL"},
		{"CONCAT(Prefix, Buf);", "CONCAT takes 3 operands, not 2"},
		{"SIZE(Box.slots, 1, Slots);", "only dimension 0"},
		{"SIZE(Box.count, 0, Slots);", "Box.count is not an array"},
		{"CONCAT(Prefix, Buf, buf);", "the destination buf is also an operand other than CONCAT's first"},
		{"CONCAT(Buf, buf, Buf);", "the destination Buf is also an operand other than CONCAT's first"},
		{"DTOS(5, Buf);", "DTOS(5, Buf): the operand 5 is not a DINT"},
		{"Buf.LEN := 0;", "Buf.LEN := …: a string's length is written by the instruction"},
		{"Parsed := Buf.DATA[0];", "Buf.DATA: a string's characters as SINTs have no nautilus form"},
	} {
		p := mustImport(t, []byte(stringsWithBody(t, c.line)))
		fb := string(p.Files["lib/Reporter.st"])
		if !strings.Contains(fb, "NOT deployable") {
			t.Errorf("%s: the routine is not marked incomplete:\n%s", c.line, fb)
		}
		var hit bool
		for _, n := range p.Notes {
			hit = hit || strings.Contains(n.String(), "st-string-refused") && strings.Contains(n.String(), c.why)
		}
		if !hit {
			t.Errorf("%s: no refusal %q; notes:\n%v", c.line, c.why, p.Notes)
		}
	}
}

// The nautilus side: the imported block runs, and each instruction's
// IEC form computes what the instruction does on text it handles.
func TestStringInstructionsRunInNautilus(t *testing.T) {
	_, p := stringsFixture(t)
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	fsys["Probe.st"] = &fstest.MapFile{Data: []byte(`PROGRAM Probe
VAR
    r : Reporter;
    box : Mailbox;
    pre : STRING := 'AB';
    sep : STRING12 := '-';
    second : BOOL;
END_VAR
VAR_EXTERNAL
    parsed : DINT; small : INT; ratio : REAL; slots : DINT;
    scaled : DINT; ready : BOOL; stored : DINT;
END_VAR
box.slots[0].tag := '17';
box.slots[1].tag := 'AB-';
IF second THEN box.slots[1].tag := 'x'; END_IF;
r(Box := box, Prefix := pre, Sep := sep, Level := 1.5, Count := 42);
parsed := r.Parsed; small := r.Small; ratio := r.Ratio; slots := r.Slots;
scaled := r.Scaled; ready := r.Ready; stored := box.slots[1].value;
second := TRUE;
END_PROGRAM
`)}
	fsys["nautilus.yaml"] = &fstest.MapFile{Data: []byte(`name: probe
tasks:
  - program: Probe.st
    scan: 10ms
tag-files: [tags/probe.yaml]
`)}
	fsys["tags/probe.yaml"] = &fstest.MapFile{Data: []byte(`- { name: parsed, role: output, type: DINT }
- { name: small, role: output, type: INT }
- { name: ratio, role: output, type: REAL }
- { name: slots, role: output, type: DINT }
- { name: scaled, role: output, type: DINT }
- { name: ready, role: output, type: BOOL }
- { name: stored, role: output, type: DINT }
`)}
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	read := func(name string) ir.Value {
		t.Helper()
		v, err := rt.Tags().ReadGlobal(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return v
	}
	rt.Scan()
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan faulted: %s", e)
	}
	// CONCAT('AB', '-') = 'AB-' matches slot 1; DTOS(42) = '42';
	// CONCAT('42', '42') = '4242'; STOD('4242'), STOD('17'), STOR('42');
	// SIZE of the 4 slots; 1.5 * 1000 and 1.5 * 2 stored as DINTs.
	for name, want := range map[string]string{
		"parsed": "4242", "small": "17", "ratio": "42", "slots": "4",
		"scaled": "3", "ready": "true", "stored": "1500",
	} {
		v := read(name)
		got := fmt.Sprint(v.I)
		switch v.Kind {
		case ir.TypeBool:
			got = fmt.Sprint(v.B)
		case ir.TypeReal:
			got = fmt.Sprint(v.F)
		}
		if got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	// The other branch: slot 1 no longer matches, Ready := 0.
	rt.Scan()
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("second scan faulted: %s", e)
	}
	if read("ready").B {
		t.Errorf("ready stays TRUE once slot 1 differs")
	}
}

// A string's value is never dropped: it is carried (a program tag's and
// an Add-On Instruction local's as the declaration's initial value, a
// controller tag's as the tag file's init:). A tag's is written back
// (#1842); an Add-On Instruction local's and a structure member's are
// noted and refused by name on the way back, since the Logix target
// writes those empty.
func TestStringValuesCarriedAndRefusedBack(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "strings.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	val := func(tag, n, typ, text string) string {
		return fmt.Sprintf(`<%s Name="%s" TagType="Base" DataType="%s" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K"><![CDATA[[%d,'%s']]]></Data>
<Data Format="String" Length="%d"><![CDATA['%s']]></Data>
</%s>`, tag, n, typ, len(text), text, len(text), text, tag)
	}
	s := string(raw)
	for old, new := range map[string]string{
		`<Tag Name="Name" TagType="Base" DataType="STRING" Constant="false" ExternalAccess="Read/Write"/>`:   val("Tag", "Name", "STRING", "pump"),
		`<Tag Name="Tick" TagType="Base" DataType="STRING12" Constant="false" ExternalAccess="Read/Write"/>`: val("Tag", "Tick", "STRING12", "it$'s"),
		`<LocalTag Name="Buf" DataType="STRING" ExternalAccess="None"/>`: `<LocalTag Name="Buf" DataType="STRING" ExternalAccess="None">
<DefaultData Format="L5K"><![CDATA[[2,'ab']]]></DefaultData>
<DefaultData Format="String" Length="2"><![CDATA['ab']]></DefaultData>
</LocalTag>`,
		`<Controller Name="StringLine" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">`: `<Controller Name="StringLine" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<Tags>
` + val("Tag", "Banner", "STRING12", "hi") + `
<Tag Name="GBox" TagType="Base" DataType="Slot" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated"><Structure DataType="Slot">
<StructureMember Name="tag" DataType="STRING">
<DataValueMember Name="LEN" DataType="DINT" Radix="Decimal" Value="2"/>
<DataValueMember Name="DATA" DataType="STRING" Radix="ASCII"><![CDATA['ok']]></DataValueMember>
</StructureMember>
<DataValueMember Name="value" DataType="DINT" Radix="Decimal" Value="0"/>
</Structure></Data>
</Tag>
</Tags>`,
	} {
		if !strings.Contains(s, old) {
			t.Fatalf("fixture lacks %q", old)
		}
		s = strings.Replace(s, old, new, 1)
	}
	p := mustImport(t, []byte(s))
	ld, fb, tags := string(p.Files["Report.ld"]), string(p.Files["lib/Reporter.st"]), string(p.Files["tags/logix.yaml"])
	for file, want := range map[string]string{
		"Report.ld":   "Name  : STRING := 'pump';",
		"Report.ld ":  "Tick  : STRING12 := 'it$'s';",
		"Reporter.st": "Buf : STRING := 'ab';",
		"logix.yaml":  "name: Banner",
		"logix.yaml ": `init: "hi"`,
	} {
		text := map[string]string{"Report.ld": ld, "Reporter.st": fb, "logix.yaml": tags}[strings.TrimSpace(file)]
		if !strings.Contains(text, want) {
			t.Errorf("%s lacks %q:\n%s", file, want, text)
		}
	}
	notes := 0
	for _, n := range p.Notes {
		if strings.Contains(n.String(), "a string's value is carried") || strings.Contains(n.String(), "Banner") && strings.Contains(n.String(), "refuses this tag's value by name") ||
			strings.Contains(n.String(), "GBox") && strings.Contains(n.String(), "refuses this tag's member tag by name") {
			notes++
		}
	}
	if notes != 2 {
		t.Errorf("%d notes on the string values, want 2 (Buf, GBox):\n%v", notes, p.Notes)
	}
	_, diags, err := writer.Write(ld, writer.Options{Controller: "StringLine", Routine: "Main", Libs: libsOf(p)})
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string]bool{}
	for _, d := range diags {
		for _, n := range []string{"Name", "Tick", "Buf"} {
			if d.Rule == "logix/init" && strings.HasPrefix(d.Message, n+": a string starts empty") {
				refused[n] = true
			}
		}
	}
	if len(refused) != 1 || !refused["Buf"] {
		t.Errorf("write-back refused %v, want Buf alone (an Add-On Instruction local): %v", refused, diags)
	}
	// With Buf's value gone, the tags' values are written.
	var libs []string
	for _, l := range libsOf(p) {
		libs = append(libs, strings.Replace(l, "Buf : STRING := 'ab';", "Buf : STRING;", 1))
	}
	doc, diags, err := writer.Write(ld, writer.Options{Controller: "StringLine", Routine: "Main", Libs: libs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back without Buf's value: %v %v", err, diags)
	}
	for name, want := range map[string]string{"Name": `<Data Format="String" Length="4">` + "\n<![CDATA['pump']]>", "Tick": `<Data Format="String" Length="4">` + "\n<![CDATA['it$'s']]>"} {
		if !regexp.MustCompile(`(?s)<Tag Name="` + name + `"[^>]*>\n` + regexp.QuoteMeta(want)).Match(doc) {
			t.Errorf("tag %s should be written with %s:\n%s", name, want, doc)
		}
	}
}

// Outside ST a string's LEN or DATA has no nautilus form: the rung is
// refused by name, never carried as a member nautilus's STRING lacks. A
// COP between strings of one type is a copy; between a STRING and a
// STRING12 it is refused (#1842).
func TestStringsOnRungs(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "strings.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	old := "<Text><![CDATA[Reporter(Rep,Inbox,Name,Tick,Lvl,Cnt);]]></Text>\n</Rung>"
	rungs := old
	for i, r := range []string{"MOV(Name.LEN,Cnt);", "EQU(Inbox.slots[0].tag.DATA[0],65)MOV(1,Cnt);", "COP(Name,Tick,1);", "COP(Name,Inbox.slots[0].tag,1);"} {
		rungs += fmt.Sprintf("\n<Rung Number=\"%d\" Type=\"N\"><Text><![CDATA[%s]]></Text></Rung>", i+1, r)
	}
	p := mustImport(t, []byte(strings.Replace(string(raw), old, rungs, 1)))
	ld := string(p.Files["Report.ld"])
	for _, want := range []string{
		"{ Inbox.slots[0].tag := Name (* @logix COP *) }",
	} {
		if !strings.Contains(ld, want) {
			t.Errorf("Report.ld lacks %q:\n%s", want, ld)
		}
	}
	for _, want := range []string{
		"string: Name.LEN: a string's LEN has no form outside ST yet (#1842)",
		"string: Inbox.slots[0].tag.DATA[0]: a string's DATA has no form outside ST yet (#1842)",
		"COP: a copy from STRING to STRING12",
	} {
		if !refusedAs(ld, want) {
			t.Errorf("Report.ld lacks a rung refused as %q:\n%s", want, ld)
		}
	}
}

// SIZE of an Add-On Instruction's array parameter is the caller's array's
// size, which the definition does not fix: refused, never folded to the
// definition's (#1842). The parameter's size is read from Dimensions, as
// a Parameter spells it.
func TestSizeOfAnArrayParameterRefused(t *testing.T) {
	s := stringsWithBody(t, "size(Vals,0,Slots);")
	old := `<Parameter Name="Box"`
	if !strings.Contains(s, old) {
		t.Fatal("fixture lacks the Box parameter")
	}
	s = strings.Replace(s, old, `<Parameter Name="Vals" TagType="Base" DataType="DINT" Dimensions="8" Usage="InOut" Required="true" Visible="true"/>
`+old, 1)
	f, err := l5x.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range f.Controller.AOIs[0].Parameters {
		if p.Name == "Vals" && p.Dimension != 8 {
			t.Errorf("Vals's size %d, want 8 (Dimensions)", p.Dimension)
		}
	}
	p := mustImport(t, []byte(s))
	var hit bool
	for _, n := range p.Notes {
		hit = hit || strings.Contains(n.String(), "st-string-refused") && strings.Contains(n.String(), "Vals is an array parameter, whose size is the caller's array's")
	}
	if !hit || !strings.Contains(string(p.Files["lib/Reporter.st"]), "NOT deployable") {
		t.Errorf("SIZE of Vals not refused:\n%v", p.Notes)
	}
}

// CONCAT's append form, the destination its first operand, imports and
// writes back as the instruction the controller runs, noted and warned:
// what is not measured is only whether nautilus's compute-then-store
// matches the controller's handling of the overlap (#1842).
func TestConcatAppendFormRoundTrip(t *testing.T) {
	s := stringsWithBody(t, "CONCAT(Buf,Prefix,Buf);", "CONCAT(buf, Sep, Buf);")
	orig, err := l5x.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	p := mustImport(t, []byte(s))
	fb := string(p.Files["lib/Reporter.st"])
	for _, want := range []string{"Buf := CONCAT(Buf, Prefix);", "Buf := CONCAT(buf, Sep);"} {
		if !strings.Contains(fb, want) {
			t.Errorf("Reporter lacks %q:\n%s", want, fb)
		}
	}
	var noted int
	for _, n := range p.Notes {
		if strings.Contains(n.String(), "st-string-refused") {
			t.Errorf("refused: %s", n)
		}
		if strings.Contains(n.String(), "CONCAT's append form is written as") && strings.Contains(n.String(), "not measured on a controller") {
			noted++
		}
	}
	if noted != 1 {
		t.Errorf("%d append-form notes, want 1: %v", noted, p.Notes)
	}
	var warns []string
	out, diags, err := writer.Write(string(p.Files["Report.ld"]), writer.Options{
		Controller: orig.Controller.Name, Routine: "Main", Libs: libsOf(p),
		Warn: func(s string) { warns = append(warns, s) },
	})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer refused: %v %v", err, diags)
	}
	back, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := strings.Join(stLogic(t, orig, "Reporter"), "\n"), strings.Join(stLogic(t, back, "Reporter"), "\n"); a != b {
		t.Errorf("logic differs:\n%s\n---\n%s", a, b)
	}
	var warned int
	for _, w := range warns {
		if strings.Contains(w, "CONCAT's append form: on a destination that is also its first operand") && strings.HasSuffix(w, "[logix/string-unmeasured]") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("warnings %q, want one for the append form", warns)
	}
}

// A string's value the Logix writer would refuse (a control byte other
// than CR and LF, a byte past ASCII, longer than its type) is carried and
// noted by name, the writer's reason given: never silent.
func TestStringValuesTheWriterRefusesAreNoted(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "strings.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(raw), `<Tag Name="Name" TagType="Base" DataType="STRING" Constant="false" ExternalAccess="Read/Write"/>`,
		`<Tag Name="Name" TagType="Base" DataType="STRING" Constant="false" ExternalAccess="Read/Write">
<Data Format="String" Length="3"><![CDATA['a$09b']]></Data>
</Tag>`, 1)
	s = strings.Replace(s, `<Controller Name="StringLine" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">`, `<Controller Name="StringLine" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<Tags>
<Tag Name="Banner" TagType="Base" DataType="STRING12" Constant="false" ExternalAccess="Read/Write">
<Data Format="String" Length="4"><![CDATA['caf$E9']]></Data>
</Tag>
</Tags>`, 1)
	p := mustImport(t, []byte(s))
	var got []string
	for _, n := range p.Notes {
		if strings.Contains(n.String(), "refuses") {
			got = append(got, n.String())
		}
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{"Name: a string's value is carried, but it is one `naut logix write` refuses by name: byte $09", "Banner", "a Logix string holds ASCII only"} {
		if !strings.Contains(all, want) {
			t.Errorf("notes lack %q:\n%s", want, all)
		}
	}
}

// A string tag always says its type in the tag file, a STRING too (#1877):
// left to its init: to imply it, a hand edit to init: 007 would make a
// number's tag, never refused as text.
func TestStringTagsAreTyped(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "strings.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(raw), `<Controller Name="StringLine" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">`, `<Controller Name="StringLine" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<Tags>
<Tag Name="Plain" TagType="Base" DataType="STRING" Constant="false" ExternalAccess="Read/Write">
<Data Format="String" Length="2"><![CDATA['hi']]></Data>
</Tag>
<Tag Name="Blank" TagType="Base" DataType="STRING" Constant="false" ExternalAccess="Read/Write"/>
</Tags>`, 1)
	p := mustImport(t, []byte(s))
	tags := string(p.Files["tags/logix.yaml"])
	for _, name := range []string{"Plain", "Blank"} {
		line := regexp.MustCompile(`(?m)^.*name: ` + name + `\b.*$`).FindString(tags)
		if !strings.Contains(line, "type: STRING") {
			t.Errorf("tag %s should say type: STRING, line %q:\n%s", name, line, tags)
		}
	}
}
