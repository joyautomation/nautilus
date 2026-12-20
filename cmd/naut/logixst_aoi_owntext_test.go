package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/diff"
)

// An ST Add-On Instruction goes to the controller as its own text (logix:
// the writer sends a block's body as a program's, comments and parentheses
// as written). An untouched import compares SAME; a controller that holds the
// text an older naut rendered (`(N > Limit)`) of a block the project has not
// changed reads EQUIVALENT-TEXT (the tree's text of the body is what that naut
// wrote), and the plans go on and still send no block.

const stAOIDoc = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Tank" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Tank" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<Modules>
<Module Name="Local" CatalogNumber="1756-L85E" Vendor="1" ProductType="14" ProductCode="168" Major="38" Minor="11" ParentModule="Local" ParentModPortId="1" Inhibited="false" MajorFault="true">
<EKey State="Disabled"/>
<Ports>
<Port Id="1" Address="0" Type="ICP" Upstream="false">
<Bus Size="17"/>
</Port>
<Port Id="2" Type="Ethernet" Upstream="false">
<Bus/>
</Port>
</Ports>
</Module>
</Modules>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Tally" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Limit" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal" Required="true" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="N" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
<Parameter Name="Pass" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
</Parameters>
<LocalTags/>
<Routines>
<Routine Name="Logic" Type="ST"><STContent>
@LINES@
</STContent></Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="A" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Y" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Cnt" TagType="Base" DataType="DINT" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs>
<Program Name="Fill" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="Inst" TagType="Base" DataType="Tally" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="Main" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(A)Tally(Inst,2)OTE(Y);]]></Text></Rung>
<Rung Number="1" Type="N"><Text><![CDATA[MOVE(Inst.N,Cnt);]]></Text></Rung>
</RLLContent></Routine>
<Routine Name="Side" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(A)OTE(Y);]]></Text></Rung>
</RLLContent></Routine>
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="CONTINUOUS" Priority="10" Watchdog="500">
<ScheduledPrograms>
<ScheduledProgram Name="Fill"/>
</ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`

func stAOIUpload(t *testing.T, lines ...string) string {
	t.Helper()
	var b strings.Builder
	for i, l := range lines {
		fmt.Fprintf(&b, "<Line Number=\"%d\"><![CDATA[%s]]></Line>\n", i, l)
	}
	return saveUpload(t, strings.Replace(stAOIDoc, "@LINES@", strings.TrimRight(b.String(), "\n"), 1))
}

func TestLogixSTBlockUntouchedImportDiffsSameAndOlderTextIsEquivalent(t *testing.T) {
	up := stAOIUpload(t, "(* tally the scan *)", "N := N + 1;", "IF N > Limit THEN EnableOut := 0; END_IF; // over", "Pass := N > Limit;")
	proj := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	out, _ := diffAll(t, proj, up)
	if !strings.Contains(out, "SAME            routine AOI:Tally/Logic\n") {
		t.Errorf("the untouched block does not diff SAME:\n%s", out)
	}

	// The controller holds what an older naut wrote of the project's block:
	// every operation in parentheses, no comments.
	older := []string{"N := (N + 1);", "IF (N > Limit) THEN", "  EnableOut := 0;", "END_IF;", "Pass := (N > Limit);"}
	check := func(name string, lines []string, want string) {
		t.Helper()
		old := stAOIUpload(t, lines...)
		out, _ := diffAll(t, proj, old)
		if !strings.Contains(out, want+"         routine AOI:Tally/Logic\n") && !strings.Contains(out, want+" routine AOI:Tally/Logic\n") && !regexp.MustCompile(want+`\s+routine AOI:Tally/Logic\n`).MatchString(out) {
			t.Errorf("%s: want %s:\n%s", name, want, out)
		}
		raw := []byte(readText(t, old))
		uf, err := l5x.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"write --onto", "online edit", "download"} {
			var p *deploy.OntoPlan
			switch mode {
			case "write --onto":
				p, err = planLogixOnto("naut logix write", proj, raw, uf, nil, false, "")
			case "online edit":
				p, err = planLogixOnto("naut logix write", proj, raw, uf, nil, true, "")
			default:
				p, err = planLogixProject("naut logix deploy", proj, raw, uf, nil, true, "", true)
			}
			if err != nil {
				t.Fatal(err)
			}
			refused := len(p.Refusals) > 0
			if refused != (want == "CHANGED") {
				t.Errorf("%s, %s: refusals %q", name, mode, p.Refusals)
			}
			for _, it := range append(append([]deploy.OntoItem{}, p.Replace...), p.Add...) {
				if strings.Contains(strings.ToLower(it.Name), "aoi") {
					t.Errorf("%s, %s: the plan sends %s", name, mode, it.Name)
				}
			}
		}
	}
	check("the older text", older, "EQUIVALENT-TEXT")
	check("an operand changed", []string{"N := (N + 1);", "IF (N > Limit) THEN", "  EnableOut := 0;", "END_IF;", "Pass := (N > Limit2);"}, "CHANGED")
	check("(N > Limit) against N >= Limit", []string{"N := (N + 1);", "IF (N >= Limit) THEN", "  EnableOut := 0;", "END_IF;", "Pass := (N > Limit);"}, "CHANGED")
	check("an EnableOut write dropped", []string{"N := (N + 1);", "IF (N > Limit) THEN", "END_IF;", "Pass := (N > Limit);"}, "CHANGED")
	check("an EnableOut write added", append(append([]string{}, older...), "EnableOut := 1;"), "CHANGED")
	check("a parenthesis a person removed", []string{"N := N + 1;", "IF (N > Limit) THEN", "  EnableOut := 0;", "END_IF;", "Pass := (N > Limit);"}, "CHANGED")

	// The project's body edited after the upgrade: its tree text moved, the
	// controller's older text is no longer the project's.
	editFile(t, filepath.Join(proj, "lib", "Tally.st"), func(s string) string {
		return strings.Replace(s, "Pass := N > Limit;", "Pass := N > Limit + 1;", 1)
	})
	check("the project edited since", older, "CHANGED")
}

// mainBase gives the project the base naut MAIN would have written at the
// import of upload: the Add-On Instruction recorded as differing, with the
// fingerprint of the tree's text of the project's body (the render an older
// naut sent).
func mainBase(t *testing.T, dir, upload string) {
	t.Helper()
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(readText(t, upload))
	uf, err := l5x.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	r := logixRenderRecorded(dir, m, uf, diff.Options{})
	var pieces []diff.Piece
	for _, pc := range r.pieces {
		if pc.Older != nil {
			pc.XML, pc.Older = pc.Older, nil
		}
		pieces = append(pieces, pc)
	}
	b, err := deploy.ReadBase(dir)
	if err != nil || b == nil {
		t.Fatalf("base: %v", err)
	}
	old := deploy.NewBase()
	if err := old.SetDiffering(raw, pieces, r.opts); err != nil {
		t.Fatal(err)
	}
	b.Differing = old.Differing
	if err := b.Write(dir); err != nil {
		t.Fatal(err)
	}
}

// A project imported by naut main, planned against by this one: the block's
// body still differs (a NOT beside an AND stays the tree's text), and what
// main recorded of it is nobody's change.
func TestLogixSTBlockUpgradedProjectIsNobodysChange(t *testing.T) {
	body := func(add string) []string {
		return []string{"(* tally the scan *)", "N := N + " + add + ";", "Pass := NOT Pass AND N > Limit;"}
	}
	proj := filepath.Join(t.TempDir(), "proj")
	up := stAOIUpload(t, body("1")...)
	captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	mainBase(t, proj, up)
	plans := func(name, upload, want string) {
		t.Helper()
		raw := []byte(readText(t, upload))
		uf, err := l5x.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"write --onto", "online edit", "download"} {
			var p *deploy.OntoPlan
			switch mode {
			case "write --onto":
				p, err = planLogixOnto("naut logix write", proj, raw, uf, nil, false, "")
			case "online edit":
				p, err = planLogixOnto("naut logix write", proj, raw, uf, nil, true, "")
			default:
				p, err = planLogixProject("naut logix deploy", proj, raw, uf, nil, true, "", true)
			}
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Join(p.Refusals, "\n")
			if (want == "") != (got == "") || !strings.Contains(got, want) {
				t.Errorf("%s, %s: refusals %q, want %q", name, mode, got, want)
			}
		}
	}
	plans("untouched", up, "")
	plans("the operand changed in Studio", stAOIUpload(t, body("2")...), "changed on the controller since the import")
	editFile(t, filepath.Join(proj, "lib", "Tally.st"), func(s string) string {
		return strings.Replace(s, "N + 1", "N + 3", 1)
	})
	plans("the project edited", up, "the project changed it since the import")
	plans("both", stAOIUpload(t, body("2")...), "both the project and the controller changed it")
}
