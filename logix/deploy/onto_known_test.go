package deploy

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/diff"
)

// knownUp is ontoUp with an Add-On Instruction that has a routine and a
// local tag, and a controller tag.
func knownUp(t *testing.T) string {
	t.Helper()
	s := strings.Replace(ontoUp, "<Tags/>\n<Programs>", `<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Pulse" Revision="1.0">
<Parameters/>
<LocalTags>
<LocalTag Name="Old" DataType="DINT" Radix="Decimal" ExternalAccess="None"/>
</LocalTags>
<Routines>
<Routine Name="Logic" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[XIC(Go)OTE(Q);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="N" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs>`, 1)
	if s == ontoUp {
		t.Fatal("ontoUp does not have what the fixture edits")
	}
	return s
}

func edited(t *testing.T, s string, pairs ...string) string {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(s, pairs[i]) != 1 {
			t.Fatalf("%d times %q", strings.Count(s, pairs[i]), pairs[i])
		}
		s = strings.Replace(s, pairs[i], pairs[i+1], 1)
	}
	return s
}

const (
	aoiRoutines = "</Routines>\n</AddOnInstructionDefinition>"
	aoiPrescan  = `<Routine Name="Prescan" Type="ST"><STContent><Line Number="0"><![CDATA[Q := 0;]]></Line></STContent></Routine>` + "\n"
	aoiOld      = `<LocalTag Name="Old" DataType="DINT" Radix="Decimal" ExternalAccess="None"/>` + "\n"
	aoiNew      = `<LocalTag Name="New" DataType="DINT" Radix="Decimal" ExternalAccess="None"/>` + "\n"
)

// An Add-On Instruction only an FBD routine uses reads REFUSED where it
// differs: an FBD write never sends it. What differed at the import is kept
// all the same, with that reason, until either side changes it. A routine or
// a local tag that is new in it is a change of it.
func TestPlanOntoKeepsARefusedItemOfTheImport(t *testing.T) {
	up := knownUp(t)
	const rev, rev2, rev3 = `Name="Pulse" Revision="1.0"`, `Name="Pulse" Revision="1.1"`, `Name="Pulse" Revision="1.2"`
	ours := edited(t, up, rev, rev2)
	plan := func(upload, decls string, b *Base) *OntoPlan {
		t.Helper()
		p, err := PlanOnto(OntoInput{Upload: []byte(upload), Pieces: fbdPieces(up, decls), Base: b})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	base := func(upload, decls string) *Base {
		t.Helper()
		b := ontoBase(t, ontoUp, ontoUp)
		if err := b.SetDiffering([]byte(upload), fbdPieces(up, decls), diff.Options{}); err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := base(up, ours)
	if e := b.Differing["aoi Pulse"]; len(b.Differing) != 1 || e.Controller == "" || e.Project == "" {
		t.Fatalf("the import recorded %v, want the block", b.Differing)
	}
	const theirs, mine = "it was changed on the controller since the import", "the project changed it since the import"
	for _, c := range []struct{ name, upload, project, says string }{
		{"untouched", up, ours, ""},
		{"the project", up, edited(t, up, rev, rev3), mine},
		{"the controller", edited(t, up, rev, rev3), ours, theirs},
		{"a routine on the controller", edited(t, up, aoiRoutines, aoiPrescan+aoiRoutines), ours, theirs},
		{"a local tag on the controller", edited(t, up, aoiOld, aoiOld+aoiNew), ours, theirs},
		{"a local tag less on the controller", edited(t, up, aoiOld, ""), ours, theirs},
		{"a routine in the project", up, edited(t, ours, aoiRoutines, aoiPrescan+aoiRoutines), mine},
	} {
		p := plan(c.upload, c.project, b)
		all := strings.Join(p.Refusals, "\n")
		if c.says != "" {
			if !strings.Contains(all, "aoi Pulse: an FBD routine write sends no AOI definition") || !strings.Contains(all, c.says) || len(p.Differing) != 0 {
				t.Errorf("%s: want a refusal that says %q: %+v", c.name, c.says, p)
			}
			continue
		}
		if all != "" || len(p.Differing) != 1 || p.Differing[0].Name != "aoi Pulse" || !strings.Contains(strings.Join(p.Differing[0].Details, ""), "an FBD routine write sends no AOI definition") {
			t.Errorf("%s: want it kept with its reason: %+v", c.name, p)
		}
	}

	// The order of the lists is nobody's edit.
	two := edited(t, up, aoiOld, aoiOld+aoiNew)
	b = base(two, edited(t, two, rev, rev2))
	if p := plan(edited(t, up, aoiOld, aoiNew+aoiOld), edited(t, two, rev, rev2), b); len(p.Refusals) != 0 || len(p.Differing) != 1 {
		t.Errorf("the local tags in another order: %+v", p)
	}
}

func fbdPieces(program, decls string) []diff.Piece {
	return []diff.Piece{{XML: []byte(program), Part: diff.PartProgram}, {XML: []byte(decls), Part: diff.PartDecls, FBDDecls: true}}
}

// What the controller's Add-On Instruction gained is named, also when the
// rest of it is the project's; of one the project lacks, only the
// instruction is.
func TestPlanOntoNamesWhatAnAddOnInstructionGained(t *testing.T) {
	up := knownUp(t)
	grown := edited(t, up, aoiRoutines, aoiPrescan+aoiRoutines, aoiOld, aoiOld+aoiNew)
	kept := func(upload, project string) string {
		t.Helper()
		p, err := PlanOnto(OntoInput{Upload: []byte(upload), Pieces: []diff.Piece{{XML: []byte(project)}}, Base: ontoBase(t, ontoUp, ontoUp)})
		if err != nil || len(p.Refusals) != 0 {
			t.Fatalf("%+v (%v)", p, err)
		}
		var names []string
		for _, it := range p.Kept {
			names = append(names, it.Name)
		}
		return strings.Join(names, ", ")
	}
	without := edited(t, up, up[strings.Index(up, "<AddOnInstructionDefinitions>"):strings.Index(up, "<Tags>\n<Tag Name=\"N\"")], "")
	for _, c := range []struct{ name, upload, project, want string }{
		{"untouched", up, up, ""},
		{"grown", grown, up, "routine AOI:Pulse/Prescan, tag AOI:Pulse.New"},
		{"not in the project", up, without, "aoi Pulse"},
	} {
		if got := kept(c.upload, c.project); got != c.want {
			t.Errorf("%s: kept %q, want %q", c.name, got, c.want)
		}
	}
}

// An entry somebody emptied is no record, and an item no fingerprint can be
// taken of is said to be that, not to have been changed.
func TestPlanOntoTakesNoEmptyRecord(t *testing.T) {
	up := knownUp(t)
	const n = `<Tag Name="N" TagType="Base" DataType="DINT"`
	other := edited(t, up, n, strings.Replace(n, "DINT", "INT", 1))
	disagree := []diff.Piece{{XML: []byte(up)}, {XML: []byte(other)}}
	const rung = "XIC(Go)OTE(Q);"
	unread := []diff.Piece{{XML: []byte(edited(t, up, rung, "XIO(Go"))}}
	const blind, changed = "it has no fingerprint, so nobody can tell whether it changed since the import", "the project or the controller changed it since the import"
	for _, c := range []struct {
		name, item, upload string
		pieces             []diff.Piece
		says               string
	}{
		{"two renders", "tag N", up, disagree, blind},
		{"a rung nobody can read", "routine AOI:Pulse/Logic", edited(t, up, rung, "XIC(Go"), unread, blind},
		{"a rung nobody can read on the controller", "routine AOI:Pulse/Logic", edited(t, up, rung, "XIC(Go"), []diff.Piece{{XML: []byte(up)}}, blind},
		{"a rung nobody can read in the project", "routine AOI:Pulse/Logic", up, unread, blind},
		{"one that has fingerprints", "tag N", up, []diff.Piece{{XML: []byte(other)}}, changed},
		{"new in the project", "udt U", up, []diff.Piece{{XML: []byte(edited(t, up, "<AddOnInstructionDefinitions>", `<DataTypes><DataType Name="U" Family="NoFamily" Class="User"><Members><Member Name="A" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType></DataTypes><AddOnInstructionDefinitions>`))}}, changed},
	} {
		entries := map[string]map[string]BaseItem{
			"no entry": {}, "an empty entry": {c.item: {}}, "half an entry": {c.item: {Controller: "c"}}, "the other half": {c.item: {Project: "p"}},
		}
		if c.says == blind {
			entries["an entry from when it had them"] = map[string]BaseItem{c.item: {Controller: "c", Project: "p"}}
		}
		for what, d := range entries {
			b := ontoBase(t, ontoUp, ontoUp)
			b.Differing = d
			p, err := PlanOnto(OntoInput{Upload: []byte(c.upload), Pieces: c.pieces, Base: b})
			if err != nil {
				t.Fatal(err)
			}
			if all := strings.Join(p.Refusals, "\n"); len(p.Differing) != 0 || !strings.Contains(all, c.item+": ") || !strings.Contains(all, c.says) {
				t.Errorf("%s, %s: want a refusal that says %q: %+v", c.name, what, c.says, p)
			}
		}
	}
}
