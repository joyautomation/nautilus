package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// A user-defined type with a member of a type nautilus cannot declare (an
// Add-On Instruction's, here a source-protected one) is imported without
// that member, and the type says so (@logix not-carried). A block with a
// local tag of such a type, or a CONTROL no rung names, says it too. A write
// that sends the type or block would take the member out of the controller's
// type, so it is refused by name; one that sends only routines goes on.
const (
	typeMember     = `<Member Name="Hm" DataType="Hidden1" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>` + "\n"
	typeMemberSaid = "type BatchPlan is here without its member(s) Hm : Hidden1"
)

func typeMemberDefs(t *testing.T) (proj, up string) {
	t.Helper()
	return defsVariant(t,
		`<DataType Name="BatchPlan"`, hiddenAOI+"\n"+`<DataType Name="BatchPlan"`,
		`<Member Name="Steps"`, typeMember+`<Member Name="Steps"`,
		"<Tags/>\n<Programs>", "<Tags>\n"+strings.Replace(planTag, "%", "plan1", 1)+"</Tags>\n<Programs>")
}

func TestLogixTypeWithoutItsMemberIsNotSent(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	proj, up := typeMemberDefs(t)
	if src := readText(t, filepath.Join(proj, "lib", "logix_types.st")); !strings.Contains(src, `(* @logix not-carried: "Hm : Hidden1" *)`+"\n  BatchPlan : STRUCT") {
		t.Fatalf("the import does not say what BatchPlan is without:\n%s", src)
	}
	doc, said, code := writeLine(t, proj)
	if code == 0 || doc != "" || !strings.Contains(said, typeMemberSaid) || !strings.Contains(said, "naut logix write --onto") {
		t.Errorf("the write: exit %d:\n%s", code, said)
	}
	editOnce(t, filepath.Join(proj, "nautilus.yaml"), "    controller: Mini\n", "    controller: Mini\n    comm-path: "+flagPath+"\n    writes: allowed\n    downloads: allowed\n")
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string { return s + "\naudit:\n  path: " + filepath.Join(proj, "journal") + "\n" })
	f.controllerL5X = readText(t, up)
	for _, args := range [][]string{{}, {"--download"}, {"--download", "--yes", "--program-mode", "--confirm", "Mini", "--plan", "0123456789abcdef"}} {
		out := ""
		said, code := captureStderr(t, func() int {
			c := 0
			out = captureStdout(t, func() int {
				c = runLogixDeploy(append(append([]string{"--agent", url}, args...), proj))
				return c
			})
			return c
		})
		if out += said; code == 0 || !strings.Contains(out, typeMemberSaid) || len(f.seen) != 0 {
			t.Errorf("%v: exit %d, the agent was asked %v:\n%s", args, code, f.seen, out)
		}
	}
}

// A CONTROL no rung of the block names is left out of it, and the block says
// so like one with a source-protected local.
func TestLogixBlockWithoutItsControlIsNotSent(t *testing.T) {
	block := `<AddOnInstructionDefinition Name="Scaler"`
	proj, _ := defsVariant(t, element(t, readText(t, defsUpload), "LevelWatch")+"\n", "",
		block, block,
		`<LocalTag Name="Gain"`, `<LocalTag Name="C" DataType="CONTROL" ExternalAccess="None"/>`+"\n"+`<LocalTag Name="Gain"`)
	if src := readText(t, filepath.Join(proj, "lib", "Scaler.ld")); !strings.Contains(src, `not-carried: "C : CONTROL"`) {
		t.Fatalf("the import does not say what Scaler is without:\n%s", src)
	}
	if _, said, code := writeLine(t, proj); code == 0 || !strings.Contains(said, "Scaler is here without its local tag(s) C : CONTROL") {
		t.Errorf("the write: exit %d:\n%s", code, said)
	}
}

// A write that does not send the type goes on: a routine of a recorded
// project, onto the controller's export and online.
func TestLogixTypeWithoutItsMemberStaysWhereRoutinesAreSent(t *testing.T) {
	holder := hiddenAOI + "\n" + `<DataType Name="Holder" Family="NoFamily" Class="User">
<Members>
<Member Name="Id" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
` + typeMember + `</Members>
</DataType>
`
	up := splitUpload(t)
	up = editUpload(t, up, "<DataTypes/>\n", "<DataTypes>\n"+holder+"</DataTypes>\n")
	up = editUpload(t, up, "<Tags>\n<Tag Name=\"Run\"", "<Tags>\n"+`<Tag Name="Hold1" TagType="Base" DataType="Holder" Constant="false" ExternalAccess="Read/Write"/>`+"\n<Tag Name=\"Run\"")
	proj := lineProject(t, up)
	if src := readText(t, filepath.Join(proj, "lib", "logix_types.st")); !strings.Contains(src, `not-carried: "Hm : Hidden1"`) {
		t.Fatalf("the import does not say what Holder is without:\n%s", src)
	}
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	doc, said, code := ontoRun(t, proj, up)
	if code != 0 || !strings.Contains(string(doc), `Name="Hm"`) || !strings.Contains(string(doc), "2000") {
		t.Errorf("--onto: exit %d:\n%s", code, said)
	}
	proj = lineProject(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	f := newLineController(t, up)
	if out, said, code := f.edit(proj); code != 0 || len(f.imports) != 1 {
		t.Errorf("online: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, said)
	}
}
