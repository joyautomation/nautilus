package deploy

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/diff"
)

// An export with no modules, imported: the project has the Local module the
// writer gives every project, the export none. The import records that
// they differed so, and a write onto that export keeps it as the
// controller has it (none): nothing a write onto an export sends is a
// module. A module the project changes or adds since, or one the
// controller gains, is a change, and refused.
func TestPlanOntoKeepsAModuleOnlyTheProjectHadAtTheImport(t *testing.T) {
	const local = `<Module Name="Local" CatalogNumber="1756-L85E" Vendor="1" ProductType="14" ProductCode="166" Major="33" Minor="11" ParentModule="Local" ParentModPortId="1" Inhibited="false" MajorFault="true"/>`
	modules := func(ms ...string) string {
		return strings.Replace(ontoUp, "<Tags/>\n<Programs>", "<Modules>\n"+strings.Join(ms, "\n")+"\n</Modules>\n<Tags/>\n<Programs>", 1)
	}
	project := modules(local)
	if project == ontoUp {
		t.Fatal("ontoUp does not have what the fixture edits")
	}
	b := ontoBase(t, ontoUp, ontoUp)
	if err := b.SetDiffering([]byte(ontoUp), []diff.Piece{{XML: []byte(project)}}, diff.Options{}); err != nil {
		t.Fatal(err)
	}
	if e := b.Differing["module Local"]; len(b.Differing) != 1 || e.Controller != diff.AbsentSum || e.Project == "" {
		t.Fatalf("the import recorded %v, want the Local module", b.Differing)
	}
	other := strings.Replace(local, `CatalogNumber="1756-L85E"`, `CatalogNumber="1756-L83E"`, 1)
	io := `<Module Name="Rack1" CatalogNumber="1756-IB16" Vendor="1" ProductType="7" ProductCode="14" Major="3" Minor="1" ParentModule="Local" ParentModPortId="1" Inhibited="false" MajorFault="false"/>`
	for _, c := range []struct {
		name, upload, project, item, says string
		base                              *Base
	}{
		{"untouched", ontoUp, project, "", "", b},
		{"another Local in the project", ontoUp, modules(other), "module Local", "the project changed it since the import", b},
		{"a module more in the project", ontoUp, modules(local, io), "module Rack1", "the project or the controller changed it since the import", b},
		{"a Local on the controller", modules(other), project, "module Local", "it was changed on the controller since the import", b},
		{"a base with no record of it", ontoUp, project, "module Local", "the project or the controller changed it since the import", ontoBase(t, ontoUp, ontoUp)},
	} {
		if c.base != b {
			c.base.Differing = map[string]BaseItem{}
		}
		p, err := PlanOnto(OntoInput{Upload: []byte(c.upload), Pieces: []diff.Piece{{XML: []byte(c.project)}}, Base: c.base})
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Join(p.Refusals, "\n")
		if c.says != "" {
			if !strings.Contains(all, c.item+": ") || !strings.Contains(all, c.says) {
				t.Errorf("%s: want a refusal of %s that says %q: %+v", c.name, c.item, c.says, p)
			}
			continue
		}
		if all != "" || len(p.Differing) != 1 || p.Differing[0].Name != "module Local" {
			t.Errorf("%s: want the Local module kept as the controller has it: %+v", c.name, p)
		}
	}
}

// Only a module is recorded so. A type only the project holds at the import
// is not: a write onto the export keeps none of it, and a later write may
// send a tag or a routine that needs it, so it is refused, as before.
func TestPlanOntoRefusesATypeOnlyTheProjectHadAtTheImport(t *testing.T) {
	const udt = `<DataTypes>
<DataType Name="T" Family="NoFamily" Class="User">
<Members>
<Member Name="A" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>
</DataTypes>
`
	project := strings.Replace(ontoUp, "<Tags/>\n<Programs>", udt+"<Tags/>\n<Programs>", 1)
	if project == ontoUp {
		t.Fatal("ontoUp does not have what the fixture edits")
	}
	b := ontoBase(t, ontoUp, ontoUp)
	if err := b.SetDiffering([]byte(ontoUp), []diff.Piece{{XML: []byte(project)}}, diff.Options{}); err != nil {
		t.Fatal(err)
	}
	if len(b.Differing) != 0 {
		t.Errorf("the import recorded %v, want nothing", b.Differing)
	}
	p, err := PlanOnto(OntoInput{Upload: []byte(ontoUp), Pieces: []diff.Piece{{XML: []byte(project)}}, Base: b})
	if err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(p.Refusals, "\n"); !strings.Contains(all, "udt T: ") {
		t.Errorf("want a refusal of udt T: refusals %q, kept %q", p.Refusals, p.Differing)
	}
}
