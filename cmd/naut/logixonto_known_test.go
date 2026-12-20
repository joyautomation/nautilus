package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
)

// studio38 is up as Studio 5000 v38 exports a 5580: every tag, the task and
// the controller say that what is new there is off.
func studio38(t *testing.T, up string) string {
	t.Helper()
	s := strings.ReplaceAll(readText(t, up), ` ExternalAccess="Read/Write">`, ` ExternalAccess="Read/Write" OpcUaAccess="None">`)
	s = strings.ReplaceAll(s, ` ExternalAccess="Read Only">`, ` ExternalAccess="Read Only" OpcUaAccess="None">`)
	s = strings.Replace(s, ` InhibitTask="false"`, ` InhibitTask="false" SynchronizeRedundancyDataDisabled="false"`, 1)
	s = strings.Replace(s, "</Controller>", "<OpcUaInfo EnabledPorts=\"\"/>\n</Controller>", 1)
	if strings.Count(s, "OpcUaAccess") < 7 || !strings.Contains(s, "SynchronizeRedundancyDataDisabled") || !strings.Contains(s, "OpcUaInfo") {
		t.Fatalf("the upload does not have what the fixture edits:\n%s", s)
	}
	return saveUpload(t, s)
}

// What v38 adds is no difference, and no line in the plan: an untouched
// project gives the upload back, and one edited routine goes alone.
func TestLogixWriteOntoAStudio38Export(t *testing.T) {
	up := studio38(t, splitUpload(t))
	proj := importOf(t, up)
	if out, code := diffAll(t, proj, up); code != 0 || !strings.Contains(out, `only in the upload: OpcUaAccess="None", which Logix Designer writes into its exports`) {
		t.Errorf("naut logix diff: exit %d:\n%s", code, out)
	}
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 || string(doc) != readText(t, up) || strings.Contains(stderr, "OpcUa") || strings.Contains(stderr, "kept") {
		t.Errorf("exit %d, want the upload back:\n%s", code, stderr)
	}
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	doc, stderr, code = ontoRun(t, proj, up)
	if code != 0 || string(doc) != strings.Replace(readText(t, up), "1000", "2000", 1) {
		t.Errorf("exit %d, want one number changed:\n%s\n%s", code, stderr, doc)
	}
	// Switched on after the import, it is a change.
	on := editUpload(t, up, `<Tag Name="Spare" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write" OpcUaAccess="None">`,
		`<Tag Name="Spare" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write" OpcUaAccess="Read/Write">`)
	if _, stderr, code := ontoRun(t, proj, on); code != 1 || !strings.Contains(stderr, "refused: tag Line.Spare: ") || !strings.Contains(stderr, "the project or the controller changed it since the import") {
		t.Errorf("OPC UA switched on: exit %d:\n%s", code, stderr)
	}
}

// What the import does not carry differs from the start. While neither side
// changes it, it is the controller's, named in every plan; a change on
// either side, or no record of the import, refuses as before.
func TestLogixWriteOntoKeepsWhatDifferedAtTheImport(t *testing.T) {
	const shared = `<Tag Name="Shared" TagType="Base" DataType="DINT" Radix="Hex" Constant="false" ExternalAccess="Read Only" OpcUaAccess="None">`
	up := studio38(t, splitUpload(t))
	up = editUpload(t, up, shared, strings.Replace(shared, "None", "Read/Write", 1))
	const head = "kept as the controller has them (they differed at the import, and neither side has changed them since):\n  tag Line.Shared\n"
	project := func(t *testing.T, proj string) {
		editProject(t, proj, filepath.Join("tags", "logix.yaml"), `external-access: "Read Only"`, `external-access: "None"`)
	}
	theirs := editUpload(t, up, `OpcUaAccess="Read/Write"`, `OpcUaAccess="Read Only"`)
	running := editUpload(t, up, `<DataValue DataType="DINT" Radix="Hex" Value="16#0000_00ff"/>`, `<DataValue DataType="DINT" Radix="Hex" Value="16#0000_0123"/>`)
	for _, c := range []struct {
		name   string
		setup  func(*testing.T, string)
		upload string
		says   string // the refusal, "" when the edit goes
	}{
		{name: "neither", upload: up},
		{name: "its value", upload: running},
		{name: "the project", setup: project, upload: up, says: "; the project changed it since the import, and only routines"},
		{name: "the controller", upload: theirs, says: "; it was changed on the controller since the import: import the controller again"},
		{name: "both", setup: project, upload: theirs, says: "; both the project and the controller changed it since the import"},
		{name: "a base without the record", upload: up, says: "; this project has no record of whether it differed at the import", setup: func(t *testing.T, proj string) {
			b, err := deploy.ReadBase(proj)
			if err != nil || len(b.Differing) != 1 {
				t.Fatalf("the import recorded %v (%v), want the one tag", b.Differing, err)
			}
			b.Differing = nil
			if err := b.Write(proj); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := importOf(t, up)
			editProject(t, proj, "Line_Calc.st", "1000", "2000")
			if c.setup != nil {
				c.setup(t, proj)
			}
			doc, stderr, code := ontoRun(t, proj, c.upload)
			if c.says != "" {
				if code != 1 || !strings.Contains(stderr, "refused: tag Line.Shared: ") || !strings.Contains(stderr, c.says) {
					t.Errorf("exit %d, want %q:\n%s", code, c.says, stderr)
				}
				return
			}
			raw, _ := os.ReadFile(c.upload)
			if code != 0 || string(doc) != strings.Replace(string(raw), "1000", "2000", 1) || !strings.Contains(stderr, head) {
				t.Errorf("exit %d, want one number changed and the tag named:\n%s\n%s", code, stderr, doc)
			}
		})
	}
}

// A controller tag only an FBD routine uses reads REFUSED where it differs.
// It is kept like any other, with that reason, until either side changes it.
func TestLogixWriteOntoKeepsARefusedItemOfTheImport(t *testing.T) {
	const beat2 = `<Tag Name="Beat2" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write"`
	up := editUpload(t, splitAOIUpload(t), "Pulse(Beat,Run)XIC(Beat.Q)Pulse(Beat2,Run)OTE(Lamp);", "XIC(Run)OTE(Lamp);")
	up = editUpload(t, up, `Operand="Flag" HideDesc="false"/>
<Wire FromID="0" ToID="1"/>`, `Operand="Flag" HideDesc="false"/>
<AddOnInstruction Name="Pulse" ID="2" X="200" Y="100" Operand="Beat2" VisiblePins="Go Q"/>
<Wire FromID="0" ToID="2" ToParam="Go"/>
<Wire FromID="2" FromParam="Q" ToID="1"/>`)
	up = editUpload(t, up, beat2, beat2+` OpcUaAccess="Read/Write"`)
	proj := importOf(t, up)
	if out, _ := diffAll(t, proj, up); !strings.Contains(out, "REFUSED         tag Beat2\n") {
		t.Fatalf("the fixture's tag is not REFUSED:\n%s", out)
	}
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 || string(doc) != strings.Replace(readText(t, up), "1000", "2000", 1) ||
		!strings.Contains(stderr, "neither side has changed them since):\n  tag Beat2\n      an FBD routine write sends no AOI definition or controller-tag data") {
		t.Errorf("exit %d, want one number changed and the tag named with its reason:\n%s", code, stderr)
	}
	theirs := editUpload(t, up, beat2+` OpcUaAccess="Read/Write"`, beat2+` OpcUaAccess="Read Only"`)
	if _, stderr, code := ontoRun(t, proj, theirs); code != 1 || !strings.Contains(stderr, "refused: tag Beat2: ") || !strings.Contains(stderr, "it was changed on the controller since the import") {
		t.Errorf("changed on the controller: exit %d:\n%s", code, stderr)
	}
}

// The online edit has the same rule: a tag that differed at the import is
// named and left, the edit goes, and the record stays for the next one. Once
// the controller's has moved, nothing is sent.
func TestLogixOnlineProjectKeepsWhatDifferedAtTheImport(t *testing.T) {
	const shared = `<Tag Name="Shared" TagType="Base" DataType="DINT" Radix="Hex" Constant="false" ExternalAccess="Read Only" OpcUaAccess="None">`
	up := studio38(t, splitUpload(t))
	up = editUpload(t, up, shared, strings.Replace(shared, "None", "Read/Write", 1))
	proj := lineProject(t, up)
	was := baseOf(t, proj).Differing
	f := newLineController(t, up)
	for i, to := range []string{"2000", "3000"} {
		editProject(t, proj, "Line_Calc.st", []string{"1000", "2000"}[i], to)
		out, stderr, code := f.edit(proj)
		if code != 0 || len(f.imports) != i+1 {
			t.Fatalf("edit %d: exit %d, %d import(s):\n%s%s", i+1, code, len(f.imports), out, stderr)
		}
		wantAll(t, out, "neither side has changed them since):\n  tag Line.Shared\n", "online edit done and verified")
		if now := baseOf(t, proj).Differing; len(was) != 1 || !reflect.DeepEqual(now, was) {
			t.Errorf("edit %d: the record is %v, was %v", i+1, now, was)
		}
	}
	if want := strings.Replace(readText(t, up), "1000", "3000", 1); f.running != want {
		t.Errorf("want one number changed:\n%s", f.running)
	}

	editProject(t, proj, "Line_Calc.st", "3000", "4000")
	f.running = strings.Replace(f.running, `OpcUaAccess="Read/Write"`, `OpcUaAccess="Read Only"`, 1)
	out, stderr, code := f.edit(proj)
	if code == 0 || len(f.imports) != 2 || !strings.Contains(out+stderr, "tag Line.Shared: ") || !strings.Contains(out+stderr, "it was changed on the controller since the import") {
		t.Errorf("the tag moved: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
}

// An export with no modules (not one Logix Designer writes: some tools do)
// imports to a project with the Local module the writer gives every
// project. Written onto that export untouched, it gives the export back,
// the module named as kept: nothing a write onto an export sends is a
// module.
func TestLogixWriteOntoAnExportWithNoModules(t *testing.T) {
	raw := readText(t, splitUpload(t))
	i, j := strings.Index(raw, "<Modules>"), strings.Index(raw, "</Modules>")
	if i < 0 || j < i {
		t.Fatalf("the upload has no modules to take out:\n%s", raw)
	}
	up := saveUpload(t, raw[:i]+raw[j+len("</Modules>\n"):])
	proj := importOf(t, up)
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 || string(doc) != readText(t, up) || !strings.Contains(stderr, "kept as the controller has them (they differed at the import, and neither side has changed them since):\n  module Local\n") {
		t.Errorf("exit %d, want the upload back and the module named:\n%s", code, stderr)
	}
}
