package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A program of one routine keeps a structure tag's start values: the import
// makes the tag a tag of the project, <Program>_<Tag>, marked with its
// program, as it does for a program that became several. It used to declare
// it VAR, which starts at zero, and `naut logix diff` of the untouched
// import said CHANGED.

// progScopeStructL5X is arrayL5X with the structure tags H (member arrays)
// and HA (an array of structures) moved into the program.
func progScopeStructL5X(t *testing.T) string {
	t.Helper()
	src := arrayL5X
	cut := func(name string) string {
		i := strings.Index(src, `<Tag Name="`+name+`" `)
		j := i + strings.Index(src[i:], "</Tag>\n") + len("</Tag>\n")
		tag := src[i:j]
		src = src[:i] + src[j:]
		return tag
	}
	// An export lists every member of every element.
	moved := cut("H") + strings.ReplaceAll(cut("HA"), "</ArrayMember></Structure>",
		`</ArrayMember><ArrayMember Name="Lvls" DataType="REAL" Dimensions="2" Radix="Float"><Element Index="[0]" Value="0.0"/><Element Index="[1]" Value="0.0"/></ArrayMember></Structure>`)
	const open = "<Program Name=\"Main\" TestEdits=\"false\" MainRoutineName=\"MainRoutine\" Disabled=\"false\" UseAsFolder=\"false\">\n<Tags>\n"
	if !strings.Contains(src, open) {
		t.Fatal("fixture not built")
	}
	return strings.Replace(src, open, open+moved, 1)
}

func progScopeImport(t *testing.T, l5xText string) (proj, up, said string) {
	t.Helper()
	dir := t.TempDir()
	up = filepath.Join(dir, "Mini.L5X")
	if err := os.WriteFile(up, []byte(l5xText), 0o644); err != nil {
		t.Fatal(err)
	}
	proj = filepath.Join(dir, "mini")
	said, code := capture(t, func() int { return runLogix([]string{"import", "--project", proj, up}) })
	if code != 0 {
		t.Fatalf("import: exit %d\n%s", code, said)
	}
	return proj, up, said
}

// progScopeWrite writes the project whole, and reads the document back.
func progScopeWrite(t *testing.T, proj string) *l5x.File {
	t.Helper()
	out := filepath.Join(t.TempDir(), "back.L5X")
	if said, code := capture(t, func() int { return runLogix([]string{"write", "-o", out, filepath.Join(proj, "Main.ld")}) }); code != 0 {
		t.Fatalf("write: exit %d\n%s", code, said)
	}
	f, err := l5x.ParseFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func programTagValue(f *l5x.File, name string) (any, bool) {
	for _, tg := range f.Controller.Programs[0].Tags {
		if tg.Name == name {
			return tg.Value, true
		}
	}
	return nil, false
}

func TestLogixProgramScopeStructureStartsAtItsValues(t *testing.T) {
	proj, up, _ := progScopeImport(t, progScopeStructL5X(t))
	tags := readText(t, filepath.Join(proj, "tags", "logix.yaml"))
	for _, want := range []string{
		`- { name: Main_H, role: input, type: Hist, init: { Lvls: [0.0, 2.5], Vals: [11] }, logix: { program: "Main" } }`,
		`- { name: Main_HA, role: input, type: "ARRAY [0..1] OF Hist", init: [{ Lvls: [], Vals: [4] }], logix: { program: "Main" } }`,
	} {
		if !strings.Contains(tags, want) {
			t.Errorf("the tag file lacks %s:\n%s", want, tags)
		}
	}
	prog := readText(t, filepath.Join(proj, "Main.ld"))
	if strings.Contains(prog, "\n    H ") || !strings.Contains(prog, "Main_H ") || !strings.Contains(prog, "Main_H.Vals[0]") {
		t.Errorf("the program does not name the tag Main_H:\n%s", prog)
	}
	// The untouched import is its own upload.
	out, errOut, _ := diffRun(t, proj, up)
	for _, name := range []string{"Main.H", "Main.HA"} {
		if strings.Contains(out, "tag "+name+"\n") {
			t.Errorf("tag %s is not SAME:\n%s%s", name, out, errOut)
		}
	}
	// Written, the tag is the program's own, and not the controller's.
	if v, _ := programTagValue(progScopeWrite(t, proj), "H"); !reflect.DeepEqual(v, map[string]any{"Lvls": []any{0.0, 2.5}, "Vals": []any{int64(11), int64(0), int64(0)}}) {
		t.Errorf("program tag H = %#v", v)
	}
	// An edit of the start value in the tag file reaches the write.
	editOnce(t, filepath.Join(proj, "tags", "logix.yaml"), "Vals: [11]", "Vals: [12]")
	back := progScopeWrite(t, proj)
	want := map[string]any{"Lvls": []any{0.0, 2.5}, "Vals": []any{int64(12), int64(0), int64(0)}}
	if v, ok := programTagValue(back, "H"); !ok || !reflect.DeepEqual(v, want) {
		t.Errorf("program tag H = %#v (found %v), want %#v", v, ok, want)
	}
	for _, tg := range back.Controller.Tags {
		if tg.Name == "H" || tg.Name == "Main_H" {
			t.Errorf("controller tag %s", tg.Name)
		}
	}
}

// progScopeRecL5X is a program whose one tag is a structure of structures:
// a nested one, and a TIMER and a COUNTER member, with values.
func progScopeRecL5X(prefix string) string {
	r := arrayL5X
	r = strings.Replace(r, "</DataTypes>", `<DataType Name="Rec" Family="NoFamily" Class="User">
<Members>
<Member Name="Id" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="In" DataType="Hist" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="Tm" DataType="TIMER" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="Cn" DataType="COUNTER" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>
</DataTypes>`, 1)
	tag := `<Tag Name="` + prefix + `R" TagType="Base" DataType="Rec" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Structure DataType="Rec">
<DataValueMember Name="Id" DataType="DINT" Radix="Decimal" Value="7"/>
<StructureMember Name="In" DataType="Hist">
<ArrayMember Name="Vals" DataType="DINT" Dimensions="3" Radix="Decimal"><Element Index="[0]" Value="3"/><Element Index="[1]" Value="0"/><Element Index="[2]" Value="0"/></ArrayMember>
<ArrayMember Name="Lvls" DataType="REAL" Dimensions="2" Radix="Float"><Element Index="[0]" Value="0.0"/><Element Index="[1]" Value="0.0"/></ArrayMember>
</StructureMember>
<StructureMember Name="Tm" DataType="TIMER">
<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"/>
<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="EN" DataType="BOOL" Value="0"/>
<DataValueMember Name="TT" DataType="BOOL" Value="0"/>
<DataValueMember Name="DN" DataType="BOOL" Value="0"/>
</StructureMember>
<StructureMember Name="Cn" DataType="COUNTER">
<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="9"/>
<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="CU" DataType="BOOL" Value="0"/>
<DataValueMember Name="CD" DataType="BOOL" Value="0"/>
<DataValueMember Name="DN" DataType="BOOL" Value="0"/>
<DataValueMember Name="OV" DataType="BOOL" Value="0"/>
<DataValueMember Name="UN" DataType="BOOL" Value="0"/>
</StructureMember>
</Structure>
</Data>
</Tag>
`
	if prefix == "" {
		r = strings.Replace(r, "<Tags>\n<Tag Name=\"Flags\"", "<Tags>\n"+tag+"<Tag Name=\"Flags\"", 1)
	} else {
		const open = "UseAsFolder=\"false\">\n<Tags>\n"
		r = strings.Replace(r, open, open+tag, 1)
	}
	return r
}

// A structure of structures, with a TIMER and a COUNTER member, starts at its
// values as a controller tag's does, and is written back so.
func TestLogixProgramScopeNestedStructureWithTimerAndCounter(t *testing.T) {
	proj, up, _ := progScopeImport(t, progScopeRecL5X("p"))
	if tags := readText(t, filepath.Join(proj, "tags", "logix.yaml")); !strings.Contains(tags, `name: Main_pR, role: input, type: Rec, init: { Cn: { ACC: 0, CD: false, CU: false, DN: false, OV: false, PRE: 9, UN: false }, Id: 7, In: { Lvls: [], Vals: [3] }, Tm: { ACC: 0, DN: false, EN: false, PRE: 5000, TT: false } }, logix: { program: "Main" }`) {
		t.Errorf("the tag file does not carry pR:\n%s", tags)
	}
	if out, errOut, _ := diffRun(t, proj, up); strings.Contains(out, "tag Main.pR\n") {
		t.Errorf("pR is not SAME:\n%s%s", out, errOut)
	}
	v, ok := programTagValue(progScopeWrite(t, proj), "pR")
	m, _ := v.(map[string]any)
	tm, _ := m["Tm"].(map[string]any)
	cn, _ := m["Cn"].(map[string]any)
	in, _ := m["In"].(map[string]any)
	if !ok || m["Id"] != int64(7) || tm["PRE"] != int64(5000) || cn["PRE"] != int64(9) || !reflect.DeepEqual(in["Vals"], []any{int64(3), int64(0), int64(0)}) {
		t.Errorf("program tag pR = %#v (found %v)", v, ok)
	}
}

// A structure that starts at its type's zero is no tag of the project: the
// program declares it, and the import is what it was.
func TestLogixProgramScopeStructureAtZeroStaysTheProgramsVar(t *testing.T) {
	src := progScopeStructL5X(t)
	src = strings.NewReplacer(`Value="11"`, `Value="0"`, `Value="2.5"`, `Value="0.0"`, `Value="4"`, `Value="0"`).Replace(src)
	proj, _, said := progScopeImport(t, src)
	tags := readText(t, filepath.Join(proj, "tags", "logix.yaml"))
	prog := readText(t, filepath.Join(proj, "Main.ld"))
	if strings.Contains(tags, "Main_H") || !strings.Contains(prog, "\n    H ") || strings.Contains(said, "start values") {
		t.Errorf("a zero structure is promoted:\n%s\n%s\n%s", tags, prog, said)
	}
}

// A program tag named like the controller tag it would become stays the
// program's VAR, with its rungs, and the import says its values are not
// carried and why.
func TestLogixProgramScopeStructureNamedLikeAControllerTag(t *testing.T) {
	src := strings.Replace(progScopeStructL5X(t), "<Tags>\n<Tag Name=\"Flags\"", `<Tags>
<Tag Name="Main_H" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="0"/></Data></Tag>
<Tag Name="Flags"`, 1)
	proj, _, said := progScopeImport(t, src)
	if !strings.Contains(said, "H (Hist): the export's start values are not carried, because Main_H is a controller tag's name (Main_H)") {
		t.Errorf("the clash is not named:\n%s", said)
	}
	prog := readText(t, filepath.Join(proj, "Main.ld"))
	if !strings.Contains(prog, "\n    H ") || !strings.Contains(prog, "{ HV := H.Vals[0] }") {
		t.Errorf("the program does not carry H and its rungs:\n%s", prog)
	}
	// The controller's own Main_H stays what it is; HA, which does not clash,
	// is still the program's.
	tags := readText(t, filepath.Join(proj, "tags", "logix.yaml"))
	if !strings.Contains(tags, "- { name: Main_H, role: input, type: DINT, init: 0 }") || !strings.Contains(tags, `name: Main_HA, role: input, type: "ARRAY [0..1] OF Hist", init: [{ Lvls: [], Vals: [4] }], logix: { program: "Main" }`) {
		t.Errorf("the tags:\n%s", tags)
	}
}

// An ST routine that spells the tag in another case: Logix names ignore case,
// so the rename follows, the comment stays as written, and the write gives
// the tag back under its own name.
func TestLogixProgramScopeStructureInAnSTRoutine(t *testing.T) {
	src := progScopeStructL5X(t)
	i := strings.Index(src, `<Routine Name="MainRoutine" Type="RLL">`)
	j := strings.Index(src, "</Routine>") + len("</Routine>")
	src = src[:i] + `<Routine Name="MainRoutine" Type="ST">
<STContent>
<Line Number="0"><![CDATA[// H holds the history, as 'H.Vals'.]]></Line>
<Line Number="1"><![CDATA[HV := H.Vals[0]; h.Lvls[1] := 3.0;]]></Line>
</STContent>
</Routine>` + src[j:]
	proj, _, _ := progScopeImport(t, src)
	text := readText(t, filepath.Join(proj, "Main.st"))
	for _, want := range []string{"// H holds the history, as 'H.Vals'.", "HV := Main_H.Vals[0]; Main_H.Lvls[1] := 3.0;"} {
		if !strings.Contains(text, want) {
			t.Errorf("the ST lacks %q:\n%s", want, text)
		}
	}
	if out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", proj}) }); code != 0 {
		t.Errorf("naut check: exit %d\n%s", code, out)
	}
	out := filepath.Join(t.TempDir(), "back.L5X")
	if said, code := capture(t, func() int { return runLogix([]string{"write", "-o", out, filepath.Join(proj, "Main.st")}) }); code != 0 {
		t.Fatalf("write: exit %d\n%s", code, said)
	}
	doc := readText(t, out)
	for _, want := range []string{"// H holds the history, as 'H.Vals'.", "HV := H.Vals[0]; H.Lvls[1] := 3.0;"} {
		if !strings.Contains(doc, want) {
			t.Errorf("the write lacks %q:\n%s", want, doc)
		}
	}
	f, err := l5x.ParseFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := programTagValue(f, "H"); !ok || !reflect.DeepEqual(v, map[string]any{"Lvls": []any{0.0, 2.5}, "Vals": []any{int64(11), int64(0), int64(0)}}) {
		t.Errorf("program tag H = %#v", v)
	}
}

// A second program: the structures cannot go back to a program of the
// project's own (the project names its Logix program once), so each is
// named, never zeroed in silence.
func TestLogixProgramScopeStructureInAProjectOfTwoPrograms(t *testing.T) {
	src := progScopeStructL5X(t)
	src = strings.Replace(src, "</Programs>", `<Program Name="Aux" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Routines><Routine Name="MainRoutine" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[OTE(Lamp);]]></Text></Rung></RLLContent></Routine></Routines>
</Program>
</Programs>`, 1)
	src = strings.Replace(src, `<ScheduledProgram Name="Main"/>`, `<ScheduledProgram Name="Main"/><ScheduledProgram Name="Aux"/>`, 1)
	proj, _, said := progScopeImport(t, src)
	if tags := readText(t, filepath.Join(proj, "tags", "logix.yaml")); strings.Contains(tags, "Main_H") {
		t.Errorf("promoted in a project of two programs:\n%s", tags)
	}
	for _, want := range []string{"H (Hist): the export's start values are not carried", "HA (Hist[2]): the export's start values are not carried"} {
		if !strings.Contains(said, want) {
			t.Errorf("the import does not say %q:\n%s", want, said)
		}
	}
}

// progArrayTag is a program-scope array tag of the given elements, as an
// export lists them (every element).
func progArrayTag(name, typ, radix string, elems ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<Tag Name="%s" TagType="Base" DataType="%s" Dimensions="%d" Radix="%s" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Array DataType="%s" Dimensions="%d" Radix="%s">`, name, typ, len(elems), radix, typ, len(elems), radix)
	for i, e := range elems {
		fmt.Fprintf(&b, `<Element Index="[%d]" Value="%s"/>`, i, e)
	}
	b.WriteString("</Array></Data></Tag>\n")
	return b.String()
}

// progScopeArraysL5X is arrayL5X with array tags of several element types
// in the program, each listing every element as an export does.
func progScopeArraysL5X() string {
	bools := make([]string, 32)
	for i := range bools {
		bools[i] = "0"
	}
	bools[3] = "1"
	tags := progArrayTag("Bs", "BOOL", "Decimal", bools...) + progArrayTag("Ss", "SINT", "Decimal", "1", "-2", "0", "0") +
		progArrayTag("Is", "INT", "Decimal", "0", "300", "0") + progArrayTag("Rs", "REAL", "Float", "0.0", "1.5", "0.0") +
		progArrayTag("Zs", "DINT", "Decimal", "0", "0")
	return strings.Replace(arrayL5X, "UseAsFolder=\"false\">\n<Tags>\n", "UseAsFolder=\"false\">\n<Tags>\n"+tags, 1)
}

const progScopeArrayTags = `- { name: Main_Bs, role: input, type: "ARRAY [0..31] OF BOOL", init: [false, false, false, true], logix: { program: "Main" } }
- { name: Main_Is, role: input, type: "ARRAY [0..2] OF INT", init: [0, 300], logix: { program: "Main" } }
- { name: Main_Loc, role: input, type: "ARRAY [0..1] OF DINT", init: [9], logix: { program: "Main" } }
- { name: Main_Rs, role: input, type: "ARRAY [0..2] OF REAL", init: [0.0, 1.5], logix: { program: "Main" } }
- { name: Main_Ss, role: input, type: "ARRAY [0..3] OF SINT", init: [1, -2], logix: { program: "Main" } }
`

// A program's array tag with start values (BOOL, SINT, INT, REAL, DINT) is a
// tag of the project, as a structure is; one at zero stays the program's VAR.
func TestLogixProgramScopeArraysStartAtTheirValues(t *testing.T) {
	proj, up, said := progScopeImport(t, progScopeArraysL5X())
	tags := readText(t, filepath.Join(proj, "tags", "logix.yaml"))
	for _, want := range strings.Split(strings.TrimSpace(progScopeArrayTags), "\n") {
		if !strings.Contains(tags, want) {
			t.Errorf("the tag file lacks %s:\n%s", want, tags)
		}
	}
	prog := readText(t, filepath.Join(proj, "Main.ld"))
	if strings.Contains(tags, "Main_Zs") || !strings.Contains(prog, "\n    Zs ") || strings.Contains(said, "Loc: a program's array starts at zero") {
		t.Errorf("a zero array is promoted, or Loc is still noted:\n%s\n%s", prog, said)
	}
	out, errOut, _ := diffRun(t, proj, up)
	for _, name := range []string{"Main.Bs", "Main.Ss", "Main.Is", "Main.Rs", "Main.Zs", "Main.Loc"} {
		if strings.Contains(out, "tag "+name+"\n") {
			t.Errorf("tag %s is not SAME:\n%s%s", name, out, errOut)
		}
	}
	back := progScopeWrite(t, proj)
	for name, want := range map[string]any{
		"Is":  []any{int64(0), int64(300), int64(0)},
		"Rs":  []any{0.0, 1.5, 0.0},
		"Loc": []any{int64(9), int64(0)},
	} {
		if v, ok := programTagValue(back, name); !ok || !reflect.DeepEqual(v, want) {
			t.Errorf("program tag %s = %#v (found %v), want %#v", name, v, ok, want)
		}
	}
	for _, tg := range back.Controller.Tags {
		if strings.HasPrefix(tg.Name, "Main_") {
			t.Errorf("controller tag %s", tg.Name)
		}
	}
	// An edit of the start value in the tag file reaches the write.
	editOnce(t, filepath.Join(proj, "tags", "logix.yaml"), "init: [0, 300]", "init: [0, 301]")
	if v, _ := programTagValue(progScopeWrite(t, proj), "Is"); !reflect.DeepEqual(v, []any{int64(0), int64(301), int64(0)}) {
		t.Errorf("after the edit, Is = %#v", v)
	}
}

// What an array of a kind the tag file cannot carry stays as it was: the
// program's VAR, noted by name. A two-dimensional array has no nautilus
// declaration, an array of strings is not in the Logix subset, and an array
// of TIMERs is the program's block instances.
func TestLogixProgramScopeArraysOfOtherKindsStayAsTheyWere(t *testing.T) {
	timers := `<Tag Name="Ts" TagType="Base" DataType="TIMER" Dimensions="2" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Array DataType="TIMER" Dimensions="2"><Element Index="[0]"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="2000"/><DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/><DataValueMember Name="EN" DataType="BOOL" Value="0"/><DataValueMember Name="TT" DataType="BOOL" Value="0"/><DataValueMember Name="DN" DataType="BOOL" Value="0"/></Structure></Element><Element Index="[1]"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="500"/><DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/><DataValueMember Name="EN" DataType="BOOL" Value="0"/><DataValueMember Name="TT" DataType="BOOL" Value="0"/><DataValueMember Name="DN" DataType="BOOL" Value="0"/></Structure></Element></Array></Data></Tag>
`
	twoD := `<Tag Name="Td" TagType="Base" DataType="DINT" Dimensions="2 3" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Array DataType="DINT" Dimensions="2 3" Radix="Decimal"><Element Index="[0,0]" Value="5"/><Element Index="[0,1]" Value="0"/><Element Index="[0,2]" Value="0"/><Element Index="[1,0]" Value="0"/><Element Index="[1,1]" Value="0"/><Element Index="[1,2]" Value="0"/></Array></Data></Tag>
`
	strs := `<Tag Name="Names" TagType="Base" DataType="STRING" Dimensions="2" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Array DataType="STRING" Dimensions="2"><Element Index="[0]"><Structure DataType="STRING"><DataValueMember Name="LEN" DataType="DINT" Radix="Decimal" Value="2"/><DataValueMember Name="DATA" DataType="STRING" Radix="ASCII"><![CDATA['ab']]></DataValueMember></Structure></Element><Element Index="[1]"><Structure DataType="STRING"><DataValueMember Name="LEN" DataType="DINT" Radix="Decimal" Value="0"/><DataValueMember Name="DATA" DataType="STRING" Radix="ASCII"><![CDATA['']]></DataValueMember></Structure></Element></Array></Data></Tag>
`
	src := strings.Replace(arrayL5X, "UseAsFolder=\"false\">\n<Tags>\n", "UseAsFolder=\"false\">\n<Tags>\n"+timers+twoD+strs, 1)
	proj, _, said := progScopeImport(t, src)
	tags := readText(t, filepath.Join(proj, "tags", "logix.yaml"))
	prog := readText(t, filepath.Join(proj, "Main.ld"))
	for _, n := range []string{"Main_Ts", "Main_Td", "Main_Names"} {
		if strings.Contains(tags, n) {
			t.Errorf("%s is promoted:\n%s", n, tags)
		}
	}
	flat := strings.Join(strings.Fields(prog), " ")
	for _, want := range []string{"Ts : ARRAY [0..1] OF TON", "Names : ARRAY [0..1] OF STRING"} {
		if !strings.Contains(flat, want) {
			t.Errorf("the program lacks %q:\n%s", want, prog)
		}
	}
	for _, want := range []string{"Names: a program's array starts at zero in nautilus; the export's values for it are not carried", "Td (DINT[2 3]): no rung names it, and nautilus has no declaration for its type, so it is not carried"} {
		if !strings.Contains(said, want) {
			t.Errorf("the import does not say %q:\n%s", want, said)
		}
	}
}

// A program array named like the controller tag it would become stays the
// program's VAR, with its values in a [...] list; so does every one in a
// project of two programs.
func TestLogixProgramScopeArrayClashAndTwoPrograms(t *testing.T) {
	clash := strings.Replace(progScopeArraysL5X(), "<Tags>\n<Tag Name=\"Flags\"", `<Tags>
<Tag Name="Main_Is" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="0"/></Data></Tag>
<Tag Name="Flags"`, 1)
	proj, up, said := progScopeImport(t, clash)
	tags := readText(t, filepath.Join(proj, "tags", "logix.yaml"))
	if strings.Contains(said, "Is (INT[3])") || !strings.Contains(readText(t, filepath.Join(proj, "Main.ld")), ":= [0, 300];") || !strings.Contains(tags, "- { name: Main_Is, role: input, type: DINT, init: 0 }") || !strings.Contains(tags, "Main_Bs") {
		t.Errorf("the clash:\n%s\n%s", said, tags)
	}
	if out, errOut, _ := diffRun(t, proj, up); strings.Contains(out, "Main.Is") {
		t.Errorf("naut logix diff does not read Is as SAME:\n%s%s", out, errOut)
	}
	two := strings.Replace(progScopeArraysL5X(), "</Programs>", `<Program Name="Aux" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Routines><Routine Name="MainRoutine" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[OTE(Lamp);]]></Text></Rung></RLLContent></Routine></Routines>
</Program>
</Programs>`, 1)
	two = strings.Replace(two, `<ScheduledProgram Name="Main"/>`, `<ScheduledProgram Name="Main"/><ScheduledProgram Name="Aux"/>`, 1)
	proj, _, said = progScopeImport(t, two)
	if tags := readText(t, filepath.Join(proj, "tags", "logix.yaml")); strings.Contains(tags, "Main_Bs") {
		t.Errorf("promoted in a project of two programs:\n%s", tags)
	}
	prog := strings.Join(strings.Fields(readText(t, filepath.Join(proj, "Main.ld"))), " ")
	for _, want := range []string{"Bs : ARRAY [0..31] OF BOOL := [FALSE, FALSE, FALSE, TRUE];", "Rs : ARRAY [0..2] OF REAL := [0.0, 1.5];"} {
		if !strings.Contains(prog, want) {
			t.Errorf("the program lacks %q:\n%s", want, prog)
		}
	}
	if strings.Contains(said, "start values are not carried") {
		t.Errorf("a note where nothing is lost:\n%s", said)
	}
}

// An ST routine that spells an array tag in another case.
func TestLogixProgramScopeArrayInAnSTRoutine(t *testing.T) {
	src := progScopeArraysL5X()
	i := strings.Index(src, `<Routine Name="MainRoutine" Type="RLL">`)
	j := strings.Index(src, "</Routine>") + len("</Routine>")
	src = src[:i] + `<Routine Name="MainRoutine" Type="ST">
<STContent>
<Line Number="0"><![CDATA[// Is keeps the counts, as 'Is[1]'.]]></Line>
<Line Number="1"><![CDATA[LV := Is[1]; is[2] := 4;]]></Line>
</STContent>
</Routine>` + src[j:]
	proj, _, _ := progScopeImport(t, src)
	text := readText(t, filepath.Join(proj, "Main.st"))
	for _, want := range []string{"// Is keeps the counts, as 'Is[1]'.", "LV := Main_Is[1]; Main_Is[2] := 4;"} {
		if !strings.Contains(text, want) {
			t.Errorf("the ST lacks %q:\n%s", want, text)
		}
	}
	if out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", proj}) }); code != 0 {
		t.Errorf("naut check: exit %d\n%s", code, out)
	}
	out := filepath.Join(t.TempDir(), "back.L5X")
	if said, code := capture(t, func() int { return runLogix([]string{"write", "-o", out, filepath.Join(proj, "Main.st")}) }); code != 0 {
		t.Fatalf("write: exit %d\n%s", code, said)
	}
	if doc := readText(t, out); !strings.Contains(doc, "LV := Is[1]; Is[2] := 4;") {
		t.Errorf("the write lacks the controller's text:\n%s", doc)
	}
}

// progScopeFBDL5X is oneTaskFBD with a structure tag H and an array tag Vs
// (both with start values) in the program, each read by the sheet.
func progScopeFBDL5X() string {
	src := oneTaskFBD
	src = strings.Replace(src, "<DataTypes/>", `<DataTypes>
<DataType Name="Hist" Family="NoFamily" Class="User">
<Members>
<Member Name="Vals" DataType="DINT" Dimension="3" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>
</DataTypes>`, 1)
	src = strings.Replace(src, `<Tag Name="Alarm" TagType="Base"`, `<Tag Name="H" TagType="Base" DataType="Hist" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="Hist"><ArrayMember Name="Vals" DataType="DINT" Dimensions="3" Radix="Decimal"><Element Index="[0]" Value="11"/><Element Index="[1]" Value="0"/><Element Index="[2]" Value="0"/></ArrayMember></Structure></Data></Tag>
`+strings.Replace(progArrayTag("Vs", "DINT", "Decimal", "7", "0", "0"), `<Data Format="Decorated">`, `<Data Format="L5K"><![CDATA[[7,0,0]]]></Data><Data Format="Decorated">`, 1)+`<Tag Name="Alarm" TagType="Base"`, 1)
	src = strings.Replace(src, `<IRef ID="1" X="60" Y="200" Operand="LevelHi" HideDesc="false"/>`, `<IRef ID="1" X="60" Y="200" Operand="LevelHi" HideDesc="false"/>
<IRef ID="2" X="60" Y="300" Operand="H.Vals[0]" HideDesc="false"/>
<IRef ID="3" X="60" Y="400" Operand="Vs[0]" HideDesc="false"/>
<ORef ID="11" X="700" Y="300" Operand="Alarm2" HideDesc="false"/>
<Block Type="GT" ID="21" X="420" Y="300" Operand="GT_02" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<Wire FromID="2" ToID="21" ToParam="SourceA"/>
<Wire FromID="3" ToID="21" ToParam="SourceB"/>
<Wire FromID="21" FromParam="Dest" ToID="11"/>`, 1)
	src = strings.Replace(src, `<Tags>
<Tag Name="LevelHi"`, `<Tags>
<Tag Name="Alarm2" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="0"/></Data></Tag>
<Tag Name="LevelHi"`, 1)
	return src
}

// A program of one FBD routine carries its structure and array tags with
// their start values, as a ladder or ST one does: the import makes them tags
// of the project, the untouched diff says SAME, and a write puts both back in
// the program with their values, an edit of the tag file included.
func TestLogixProgramScopeStructureAndArrayInAnFBDRoutineStartAtTheirValues(t *testing.T) {
	proj, up, said := progScopeImport(t, progScopeFBDL5X())
	tags := readText(t, filepath.Join(proj, "tags", "logix.yaml"))
	for _, want := range []string{"name: Line_H,", "name: Line_Vs,", "logix: { program: \"Line\" }"} {
		if !strings.Contains(tags, want) {
			t.Errorf("the tag file lacks %q:\n%s", want, tags)
		}
	}
	if strings.Contains(said, "start values are not carried") {
		t.Errorf("the import still notes the start values as not carried:\n%s", said)
	}
	if out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", proj}) }); code != 0 {
		t.Fatalf("naut check: exit %d\n%s", code, out)
	}
	out, errOut, _ := diffRun(t, proj, up)
	for _, name := range []string{"Line.H", "Line.Vs"} {
		if strings.Contains(out, "tag "+name+"\n") {
			t.Errorf("tag %s is not SAME:\n%s%s", name, out, errOut)
		}
	}
	if strings.Contains(out+errOut, "REFUSED         routine") {
		t.Errorf("the diff refuses the routine:\n%s%s", out, errOut)
	}
	write := func() *l5x.File {
		p, err := loadLogixProjectTask(proj, 0, true)
		if err != nil {
			t.Fatal(err)
		}
		wopts := logixWriterOptions(p, p.target.Program, p.target.Routine, nil, &diff.Options{Refuse: map[string]string{}})
		wopts.Upload = nil
		doc, diags, err := writer.WriteRoutine("Line.fbd", p.source, wopts)
		if err != nil || len(diags) > 0 {
			t.Fatalf("write: %v %v", err, diags)
		}
		f, err := l5x.Parse(doc)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	progTag := func(f *l5x.File, name string) (any, bool) {
		for _, p := range f.Controller.Programs {
			if p.Name != "Line" {
				continue
			}
			for _, tg := range p.Tags {
				if tg.Name == name {
					return tg.Value, true
				}
			}
		}
		return nil, false
	}
	back := write()
	if v, ok := progTag(back, "H"); !ok || !reflect.DeepEqual(v, map[string]any{"Vals": []any{int64(11), int64(0), int64(0)}}) {
		t.Errorf("program tag H = %#v (found %v)", v, ok)
	}
	if v, ok := progTag(back, "Vs"); !ok || !reflect.DeepEqual(v, []any{int64(7), int64(0), int64(0)}) {
		t.Errorf("program tag Vs = %#v (found %v)", v, ok)
	}
	for _, tg := range back.Controller.Tags {
		if tg.Name == "H" || tg.Name == "Vs" || strings.HasPrefix(tg.Name, "Line_") {
			t.Errorf("controller tag %s", tg.Name)
		}
	}
	// An edit of a start value in the tag file reaches the write.
	editOnce(t, filepath.Join(proj, "tags", "logix.yaml"), "Vals: [11]", "Vals: [12]")
	if v, _ := progTag(write(), "H"); !reflect.DeepEqual(v, map[string]any{"Vals": []any{int64(12), int64(0), int64(0)}}) {
		t.Errorf("after the edit, H = %#v", v)
	}
}

// progScopeFBDStringL5X is progScopeFBDL5X with a structure tag Lb that holds
// text in a STRING member.
func progScopeFBDStringL5X() string {
	src := progScopeFBDL5X()
	src = strings.Replace(src, "</DataTypes>", `<DataType Name="Label" Family="NoFamily" Class="User">
<Members>
<Member Name="On" DataType="BOOL" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="Text" DataType="STRING" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>
</DataTypes>`, 1)
	src = strings.Replace(src, `<Tag Name="Alarm" TagType="Base"`, `<Tag Name="Lb" TagType="Base" DataType="Label" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="Label"><DataValueMember Name="On" DataType="BOOL" Value="1"/><StructureMember Name="Text" DataType="STRING"><DataValueMember Name="LEN" DataType="DINT" Radix="Decimal" Value="3"/><DataValueMember Name="DATA" DataType="STRING" Radix="ASCII"><![CDATA['Wet']]></DataValueMember></StructureMember></Structure></Data></Tag>
<Tag Name="Alarm" TagType="Base"`, 1)
	return src
}

// A program tag with text in a STRING member (the Logix target writes a string
// empty, #1842, so the write refuses the tag by name and with it the whole
// routine) stays the program's VAR, noted by name, in a program of one FBD
// routine as in a ladder one: the routine writes, its diff is not refused.
func TestLogixProgramScopeStructureWithStringTextStaysTheProgramsVar(t *testing.T) {
	proj, up, said := progScopeImport(t, progScopeFBDStringL5X())
	tags := readText(t, filepath.Join(proj, "tags", "logix.yaml"))
	if strings.Contains(tags, "Line_Lb") || !strings.Contains(tags, "Line_H") {
		t.Errorf("Lb is promoted, or H is not:\n%s", tags)
	}
	if want := "Lb (Label): the export's start values are not carried, because its member Text holds text"; !strings.Contains(said, want) {
		t.Errorf("the import does not say %q:\n%s", want, said)
	}
	if out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", proj}) }); code != 0 {
		t.Fatalf("naut check: exit %d\n%s", code, out)
	}
	out, errOut, _ := diffRun(t, proj, up)
	if strings.Contains(out+errOut, "REFUSED         routine") {
		t.Errorf("the diff refuses the routine:\n%s%s", out, errOut)
	}
}
