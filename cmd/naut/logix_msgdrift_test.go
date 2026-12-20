package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// A READ call's MESSAGE tag (the import's form of an MSG rung) and an unsent
// MESSAGE tag with the same parameters.
const sentMessage = `<Tag Name="RdOne" TagType="Base" DataType="MESSAGE" ExternalAccess="Read/Write">
<Data Format="Message">
<MessageParameters MessageType="CIP Data Table Read" RemoteElement="Remote[1]" RequestedLength="1" ConnectedFlag="1" ConnectionPath="2, 192.0.2.40" CommTypeCode="0" LocalIndex="0" LocalElement="Count" CacheConnections="true"/>
</Data>
</Tag>
`

// A MESSAGE tag's parameters changed on the controller or in the project
// since the import are not sent over, and not passed in silence: the edit is
// refused naming the tag, whoever changed it (the base records no message
// parameters, so the plan cannot tell the two apart), for both kinds of
// MSG, in `naut logix write --onto` and in `naut logix deploy --online`.
// Changed to the same value on both sides, or not changed, the edit goes.
func TestLogixMessageParametersDriftIsRefused(t *testing.T) {
	kinds := []struct {
		name, tag, up string
		srcFile       string // the project file that holds the parameter
		from, to      string // the parameter in the project
	}{
		{"an unsent MESSAGE tag", "RdMsg",
			editUpload(t, splitUpload(t), "</Tags>\n<Programs", strings.ReplaceAll(unsentMessages, "Buf[0]", "Count")+"</Tags>\n<Programs"),
			filepath.Join("tags", "logix.yaml"), `CacheConnections=\"true\"`, `CacheConnections=\"false\"`},
		{"a READ call's tag", "RdOne", "", "nautilus.yaml", `cache-connections: "true"`, `cache-connections: "false"`},
	}
	// The READ call: an MSG rung in the unscheduled routine.
	kinds[1].up = editUpload(t, editUpload(t, splitUpload(t), "XIC(Run)OTE(Lamp);]]>", "XIC(Run)MSG(RdOne);]]>"),
		"</Tags>\n<Programs", sentMessage+"</Tags>\n<Programs")
	for _, k := range kinds {
		for _, c := range []struct {
			name     string
			ctl, src bool
			refused  bool
		}{
			{"controller only", true, false, true},
			{"project only", false, true, true},
			{"both, to the same value", true, true, false},
			{"neither", false, false, false},
		} {
			ctlUp := k.up
			if c.ctl {
				ctlUp = editUpload(t, k.up, `CacheConnections="true"`, `CacheConnections="false"`)
			}
			prep := func() string {
				proj := lineProject(t, k.up)
				editProject(t, proj, "Line_Calc.st", "1000", "2000")
				if c.src {
					editProject(t, proj, k.srcFile, k.from, k.to)
				}
				return proj
			}
			t.Run(k.name+"/"+c.name+"/write --onto", func(t *testing.T) {
				doc, stderr, code := ontoRun(t, prep(), ctlUp)
				if c.refused {
					if code == 0 || doc != nil || !strings.Contains(stderr, "tag "+k.tag+": message parameters differ") {
						t.Errorf("exit %d, doc %d bytes:\n%s", code, len(doc), stderr)
					}
				} else if code != 0 || doc == nil {
					t.Errorf("exit %d, doc %d bytes:\n%s", code, len(doc), stderr)
				}
			})
			t.Run(k.name+"/"+c.name+"/deploy --online", func(t *testing.T) {
				f := newLineController(t, k.up)
				f.running = strings.Replace(f.running, `CacheConnections="true"`, map[bool]string{true: `CacheConnections="false"`, false: `CacheConnections="true"`}[c.ctl], 1)
				_, stderr, code := f.edit(prep())
				if c.refused {
					if code != 1 || len(f.imports) != 0 || !strings.Contains(stderr, "tag "+k.tag+": message parameters differ") {
						t.Errorf("exit %d, %d import(s):\n%s", code, len(f.imports), stderr)
					}
				} else if code != 0 || len(f.imports) != 1 {
					t.Errorf("exit %d, %d import(s):\n%s", code, len(f.imports), stderr)
				}
			})
		}
	}
}
