package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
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
	man := readText(t, filepath.Join(proj, "nautilus.yaml"))
	prog := readText(t, filepath.Join(proj, "Main.ld"))
	if strings.Contains(tags, "Main_H") || strings.Contains(man, "\n    program:") || !strings.Contains(prog, "\n    H ") || strings.Contains(said, "start values") {
		t.Errorf("a zero structure is promoted:\n%s\n%s\n%s\n%s", tags, man, prog, said)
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
