package importer

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
)

// A STRING tag's export value reaches the loaded project byte for byte when
// the tag file can carry it, $00 included. One with a byte above $7F cannot:
// YAML is Unicode, so the byte would come back as U+FFFD (or, decoded as a
// character, as two bytes a peer reading the SINTs never sent). That tag
// starts empty, and the import says so (#1568).
func TestStringInitBytesSurviveTheTagFile(t *testing.T) {
	for _, tc := range []struct{ data, want, note string }{
		{"'A$00B$7F'", "A\x00B\x7f", ""},
		{"'$80$FF$00x'", "", "bytes above $7F"},
	} {
		str := `<Tag Name="s" TagType="Base" DataType="STRING" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated"><Structure DataType="STRING"><DataValueMember Name="LEN" DataType="DINT" Radix="Decimal" Value="4"/><DataValueMember Name="DATA" DataType="STRING" Radix="ASCII"><![CDATA[` + tc.data + `]]></DataValueMember></Structure></Data>
</Tag>
`
		doc := strings.Replace(string(miniL5X([]string{"a:BOOL"}, "XIC(a)OTE(a);")), "<Tags>\n", "<Tags>\n"+str, 1)
		p := mustImport(t, []byte(doc))
		fsys := fstest.MapFS{}
		for n, b := range p.Files {
			fsys[n] = &fstest.MapFile{Data: b}
		}
		pr, err := project.Load(fsys, "nautilus.yaml")
		if err != nil {
			t.Fatalf("%s: %v", tc.data, err)
		}
		var got any = "<no tag s>"
		for _, d := range pr.Runtime.Tags {
			if d.Name == "s" {
				got = d.Init
			}
		}
		if got != tc.want {
			t.Errorf("%s: init %q, want %q", tc.data, got, tc.want)
		}
		noted := false
		for _, n := range p.Notes {
			noted = noted || strings.Contains(n.String(), tc.note) && tc.note != ""
		}
		if noted != (tc.note != "") {
			t.Errorf("%s: note about %q: %v; notes %v", tc.data, tc.note, noted, p.Notes)
		}
	}
}
