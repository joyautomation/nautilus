package l5x

import (
	"strings"
	"testing"
)

// The outline is what the extension's Logix tree is built from, so every
// routine has to be in it whatever its language: a tree that only listed
// ladder would hide most of a program written in FBD, which is exactly
// how an FBD-heavy project looked like one NOP rung.
func TestOutlineListsEveryRoutineInEveryLanguage(t *testing.T) {
	f, err := ParseFile("testdata/logixview.L5X")
	if err != nil {
		t.Fatal(err)
	}
	o := ProjectOutline(f)
	if o.Controller != "ViewDemo" {
		t.Errorf("controller = %q", o.Controller)
	}
	got := map[string]string{}
	for _, p := range o.Programs {
		for _, r := range p.Routines {
			got[r.Ref] = r.Type
		}
	}
	for _, a := range o.AOIs {
		for _, r := range a.Routines {
			got[r.Ref] = r.Type
		}
	}
	want := map[string]string{
		"Program:MainProgram/MainRoutine": "RLL",
		"Program:MainProgram/FlowLogic":   "FBD",
		"Program:MainProgram/Totals":      "ST",
		"Program:Aux/Tally":               "RLL",
		"Program:Spare/Main":              "RLL",
		"AOI:Scaler/Logic":                "RLL",
		"AOI:Scaler/Prescan":              "ST",
	}
	for ref, typ := range want {
		if got[ref] != typ {
			t.Errorf("routine %s: type %q, want %q", ref, got[ref], typ)
		}
	}
	if len(got) != len(want) {
		t.Errorf("outline lists %d routines, want %d: %v", len(got), len(want), got)
	}
	if len(o.Programs) != 3 || o.Programs[0].Main != "MainRoutine" || o.Programs[1].Main != "Tally" {
		t.Errorf("programs/main routines wrong: %+v", o.Programs)
	}
	if o.Programs[0].Disabled || !o.Programs[2].Disabled {
		t.Errorf("disabled flags wrong: %+v", o.Programs)
	}
	if len(o.Tasks) != 2 {
		t.Fatalf("tasks = %+v", o.Tasks)
	}
	if tk := o.Tasks[0]; tk.Name != "MainTask" || tk.Type != "CONTINUOUS" || tk.RateMs != 0 || strings.Join(tk.Programs, ",") != "MainProgram" {
		t.Errorf("task 0 = %+v", tk)
	}
	if tk := o.Tasks[1]; tk.Name != "Fast" || tk.Type != "PERIODIC" || tk.RateMs != 10 || strings.Join(tk.Programs, ",") != "Aux" {
		t.Errorf("task 1 = %+v", tk)
	}
}

// A ref is what the viewer hands back to select the routine: every RLL ref
// has to select exactly that routine and nothing else, AOI routines
// included, so every rung drawn is one of its rungs and carries its scope.
func TestOutlineRefsSelectTheirRoutine(t *testing.T) {
	f, err := ParseFile("testdata/logixview.L5X")
	if err != nil {
		t.Fatal(err)
	}
	o := ProjectOutline(f)
	type want struct {
		scope string
		r     *Routine
	}
	byRef := map[string]want{}
	for _, p := range f.Controller.Programs {
		for _, r := range p.Routines {
			byRef["Program:"+p.Name+"/"+r.Name] = want{"Program:" + p.Name, r}
		}
	}
	for _, a := range f.Controller.AOIs {
		for _, r := range a.Routines {
			byRef["AOI:"+a.Name+"/"+r.Name] = want{"AOI:" + a.Name, r}
		}
	}
	var refs []OutlineRoutine
	for _, p := range o.Programs {
		refs = append(refs, p.Routines...)
	}
	for _, a := range o.AOIs {
		refs = append(refs, a.Routines...)
	}
	n := 0
	for _, r := range refs {
		if r.Type != "RLL" {
			continue
		}
		n++
		w, ok := byRef[r.Ref]
		if !ok {
			t.Errorf("ref %q names no routine", r.Ref)
			continue
		}
		m, err := Ladder(f, LadderOptions{Routine: r.Ref, AOIs: true})
		if err != nil {
			t.Errorf("%s: %v", r.Ref, err)
			continue
		}
		if len(m.Rungs) != len(w.r.Rungs) {
			t.Errorf("%s: drew %d rungs, the routine has %d", r.Ref, len(m.Rungs), len(w.r.Rungs))
		}
		for i, g := range m.Rungs {
			if g.Scope != w.scope || i < len(w.r.Rungs) && g.Line != w.r.Rungs[i].Line {
				t.Errorf("%s: rung %d is scope %q line %d, want %q line %d", r.Ref, i, g.Scope, g.Line, w.scope, w.r.Rungs[i].Line)
			}
		}
	}
	if n != 4 {
		t.Errorf("checked %d RLL refs, want 4", n)
	}
}

// A program and an Add-On Instruction may share a name; the scope form of
// a ref still selects only the one it names.
func TestScopedRefTellsAProgramFromAnAOI(t *testing.T) {
	const src = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" TargetName="Twin" TargetType="Controller" ContainsContext="true">
<Controller Use="Target" Name="Twin">
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Pump" Revision="1.0">
<Routines><Routine Name="Logic" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung>
</RLLContent></Routine></Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Programs>
<Program Name="Pump" MainRoutineName="Logic">
<Routines><Routine Name="Logic" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung>
<Rung Number="1" Type="N"><Text><![CDATA[NOP();]]></Text></Rung>
</RLLContent></Routine></Routines>
</Program>
</Programs>
</Controller>
</RSLogix5000Content>
`
	f, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for ref, rungs := range map[string]int{"Program:Pump/Logic": 2, "AOI:Pump/Logic": 1} {
		m, err := Ladder(f, LadderOptions{Routine: ref, AOIs: true})
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		if len(m.Rungs) != rungs {
			t.Errorf("%s drew %d rungs, want %d", ref, len(m.Rungs), rungs)
		}
	}
}

// An AOI's logic runs in an instance, and the viewer offers the instances
// to pick from: controller- and program-scope tags of the AOI's type, an
// array of them, matched without regard to case, never an alias.
func TestOutlineFindsAOIInstances(t *testing.T) {
	const src = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" TargetName="Inst" TargetType="Controller" ContainsContext="true">
<Controller Use="Target" Name="Inst">
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Valve" Revision="2.1">
<Routines><Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung></RLLContent></Routine></Routines>
</AddOnInstructionDefinition>
<AddOnInstructionDefinition Name="Unused" Revision="1.0">
<Routines><Routine Name="Logic" Type="ST"><STContent><Line Number="0"><![CDATA[;]]></Line></STContent></Routine></Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="V1" TagType="Base" DataType="Valve"/>
<Tag Name="Bank" TagType="Base" DataType="VALVE" Dimensions="4"/>
<Tag Name="V1Alias" TagType="Alias" AliasFor="V1"/>
<Tag Name="Other" TagType="Base" DataType="DINT"/>
</Tags>
<Programs>
<Program Name="P" MainRoutineName="R">
<Tags><Tag Name="Local" TagType="Base" DataType="Valve"/></Tags>
<Routines><Routine Name="R" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung></RLLContent></Routine></Routines>
</Program>
</Programs>
</Controller>
</RSLogix5000Content>
`
	f, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	o := ProjectOutline(f)
	if len(o.AOIs) != 2 {
		t.Fatalf("AOIs = %+v", o.AOIs)
	}
	v := o.AOIs[0]
	if v.Name != "Valve" || v.Revision != "2.1" {
		t.Errorf("AOI = %+v", v)
	}
	want := []AOIInstance{{Tag: "V1"}, {Tag: "Bank", Dims: "4"}, {Tag: "Local", Scope: "Program:P"}}
	if len(v.Instances) != len(want) {
		t.Fatalf("instances = %+v, want %+v", v.Instances, want)
	}
	for i := range want {
		if v.Instances[i] != want[i] {
			t.Errorf("instance %d = %+v, want %+v", i, v.Instances[i], want[i])
		}
	}
	if u := o.AOIs[1]; len(u.Instances) != 0 || u.Instances == nil {
		t.Errorf("an AOI with no instances must list none (as [], not null): %+v", u.Instances)
	}
}

func TestOutlineOfNothingIsEmptyNotNil(t *testing.T) {
	o := ProjectOutline(nil)
	if o.Tasks == nil || o.Programs == nil || o.AOIs == nil {
		t.Errorf("empty outline has nil lists (JSON null): %+v", o)
	}
}

// An SFC routine is listed in its language too: the view says it is not
// drawn rather than hiding it. (The fixture has none: Logix Designer will
// not import an SFC stub without its step tags, and the fixture is kept
// importable.)
func TestOutlineListsAnSFCRoutine(t *testing.T) {
	const src = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" TargetName="Seq" TargetType="Controller" ContainsContext="true">
<Controller Use="Target" Name="Seq">
<Programs>
<Program Name="P" MainRoutineName="Chart">
<Routines>
<Routine Name="Chart" Type="SFC"><SFCContent><Step ID="0" X="100" Y="100" Operand="Step_000" InitialStep="true"/></SFCContent></Routine>
</Routines>
</Program>
</Programs>
</Controller>
</RSLogix5000Content>
`
	f, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	o := ProjectOutline(f)
	if len(o.Programs) != 1 || len(o.Programs[0].Routines) != 1 || o.Programs[0].Routines[0].Type != "SFC" || o.Programs[0].Routines[0].Ref != "Program:P/Chart" {
		t.Errorf("outline = %+v", o.Programs)
	}
}
