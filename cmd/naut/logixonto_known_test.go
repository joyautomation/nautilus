package main

import (
	"os"
	"path/filepath"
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
	if code != 0 || string(doc) != readText(t, up) || strings.Contains(stderr, "OpcUa") {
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
