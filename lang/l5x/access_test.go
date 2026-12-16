package l5x

import (
	"reflect"
	"testing"
)

func accessFixture() *File {
	return &File{Controller: &Controller{
		DataTypes: []*DataType{
			{Name: "Pump", Members: []Member{
				{Name: "Cmd", DataType: "BOOL"},
				{Name: "Secret", DataType: "DINT", ExternalAccess: "None"},
				{Name: "Inner", DataType: "Pump2"},
			}},
			{Name: "Pump2", Members: []Member{{Name: "Hid", DataType: "DINT", ExternalAccess: "None"}}},
		},
		AOIs: []*AddOnInstruction{{Name: "Valve", Parameters: []Parameter{
			{Name: "Cfg", DataType: "DINT", ExternalAccess: "None"}, {Name: "Open", DataType: "BOOL"},
		}}},
		Tags: []*Tag{
			{Name: "Hidden", DataType: "DINT", ExternalAccess: "None"},
			{Name: "Shown", DataType: "DINT", ExternalAccess: "Read/Write"},
			{Name: "P1", DataType: "Pump", ExternalAccess: "Read/Write"},
			{Name: "V1", DataType: "Valve"},
			{Name: "Shadow", DataType: "DINT", ExternalAccess: "None"},
			{Name: "AliasHidden", TagType: "Alias", AliasFor: "Hidden", ExternalAccess: ""},
			{Name: "AliasOwn", TagType: "Alias", AliasFor: "Hidden", ExternalAccess: "Read/Write"},
			{Name: "AliasP", TagType: "Alias", AliasFor: "P1", ExternalAccess: "Read/Write"},
			{Name: "S", DataType: "DINT"},
			{Name: "N", DataType: "DINT", ExternalAccess: "None"},
			{Name: "I", DataType: "DINT", ExternalAccess: "None"},
			{Name: "AliasMem", TagType: "Alias", AliasFor: "P1.Secret"},
		},
		Programs: []*Program{{Name: "Main", Tags: []*Tag{
			{Name: "Shadow", DataType: "DINT", ExternalAccess: "Read/Write"},
			{Name: "Local", DataType: "DINT", ExternalAccess: "None"},
		}}},
	}}
}

func TestNoAccessOperands(t *testing.T) {
	f := accessFixture()
	cases := []struct {
		name, scope, rung string
		want              []string
	}{
		{"tag None", "Program:Main", "XIC(Hidden)OTE(Shown);", []string{"Hidden"}},
		{"program tag shadows controller tag", "Program:Main", "MOV(Shadow,Shown);", nil},
		{"program tag None", "Program:Main", "XIC(Local);", []string{"Local"}},
		{"controller tag seen from another program", "Program:Other", "MOV(Shadow,Shown);", []string{"Shadow"}},
		{"alias with no stated access follows its target", "Program:Main", "XIC(AliasHidden);", []string{"AliasHidden"}},
		{"alias with its own stated access governs", "Program:Main", "XIC(AliasOwn);", nil},
		{"alias of a hidden member", "Program:Main", "XIC(AliasMem);", []string{"AliasMem"}},
		{"member None under a Read/Write tag", "Program:Main", "XIC(P1.Cmd)MOV(P1.Secret,Shown);", []string{"P1.Secret"}},
		{"alias with its own access still hides the target type's member", "Program:Main", "MOV(AliasP.Secret,Shown)XIC(AliasP.Cmd);", []string{"AliasP.Secret"}},
		{"a status flag or rack point's tail is not a tag", "Program:Main", "XIC(S:N)XIC(Local:1:I.Data.3);", nil},
		{"nested member", "Program:Main", "MOV(P1.Inner.Hid,Shown);", []string{"P1.Inner.Hid"}},
		{"AOI parameter None", "Program:Main", "XIC(V1.Open)MOV(V1.Cfg,Shown);", []string{"V1.Cfg"}},
		{"names fold case, listed once as first written", "Program:Main", "XIC(hidden)XIC(HIDDEN);", []string{"hidden"}},
		{"a rack point, a number and a string are no operands", "Program:Main", "XIC(Local:1:I.Data.3)MOV(5,Shown)MOV('Hidden',Shown);", nil},
		{"expression operands", "Program:Main", "CPT(Shown,Hidden + 1);", []string{"Hidden"}},
		{"an AOI routine lists none", "AOI:Valve", "XIC(Hidden);", nil},
		{"unparsable rung lists none", "Program:Main", "XIC(Hidden", nil},
	}
	for _, c := range cases {
		if got := NoAccessOperands(f, c.scope, c.rung); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

// The rung model carries the list, so `naut logix graph` emits it.
func TestLadderRungCarriesNoAccess(t *testing.T) {
	f := accessFixture()
	f.Controller.Programs[0].Routines = []*Routine{{Name: "R", Type: "RLL", Rungs: []Rung{
		{Number: 0, Text: "XIC(Hidden)OTE(Shown);"}, {Number: 1, Text: "XIC(Shown)OTE(Shadow);"},
	}}}
	m, err := Ladder(f, LadderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Rungs[0].NoAccess; !reflect.DeepEqual(got, []string{"Hidden"}) {
		t.Errorf("rung 0: %q", got)
	}
	if got := m.Rungs[1].NoAccess; got != nil {
		t.Errorf("rung 1 (program Shadow is Read/Write): %q", got)
	}
}

// An FBD routine's model lists its variable chips at External Access None.
func TestFBDModelCarriesNoAccess(t *testing.T) {
	f, err := ParseFile("testdata/logixview.L5X")
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range f.Controller.Tags {
		if tg.Name == "FlowRaw" {
			tg.ExternalAccess = "None" // a controller tag
		}
	}
	for _, tg := range f.Controller.Programs[0].Tags {
		if tg.Name == "Started" {
			tg.ExternalAccess = "None" // a program tag (a coil chip)
		}
	}
	m, err := FBD(f, "Program:MainProgram/FlowLogic")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"FlowRaw", "Started"}; !reflect.DeepEqual(m.NoAccess, want) {
		t.Errorf("NoAccess = %q, want %q", m.NoAccess, want)
	}
	// A connector chip ("▷ Name") is no tag, whatever tag shares its name.
	if got := NoAccessLabels(f, "Program:MainProgram", []string{"▷ FlowRaw", "flowraw"}); !reflect.DeepEqual(got, []string{"flowraw"}) {
		t.Errorf("connector label: %q", got)
	}
	// Nothing at None: the field is absent.
	f2, _ := ParseFile("testdata/logixview.L5X")
	if m2, _ := FBD(f2, "Program:MainProgram/FlowLogic"); m2.NoAccess != nil {
		t.Errorf("NoAccess = %q on a project with nothing at None", m2.NoAccess)
	}
}

// A controller tag's alias names a controller tag: a program tag of the
// target's name, hidden or shown, does not take its place.
func TestControllerAliasResolvesAmongControllerTags(t *testing.T) {
	f := accessFixture()
	f.Controller.Tags = append(f.Controller.Tags, &Tag{Name: "AliasShadow", TagType: "Alias", AliasFor: "Shadow"}) // controller Shadow: None
	// Main's own Shadow is Read/Write; the alias, a controller tag, still reaches the hidden one.
	if got := NoAccessOperands(f, "Program:Main", "XIC(AliasShadow);"); !reflect.DeepEqual(got, []string{"AliasShadow"}) {
		t.Errorf("controller alias: %q, want it hidden through the controller's Shadow", got)
	}
	// A program alias does see its program's tag first.
	f.Controller.Programs[0].Tags = append(f.Controller.Programs[0].Tags, &Tag{Name: "PAlias", TagType: "Alias", AliasFor: "Shadow", Scope: "Main"})
	if got := NoAccessOperands(f, "Program:Main", "XIC(PAlias);"); got != nil {
		t.Errorf("program alias: %q, want its program's Read/Write Shadow", got)
	}
}
