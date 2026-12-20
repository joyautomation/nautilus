package main

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// aoiDescribed is the controller's export: the Pulse Add-On Instruction with a
// description on its parameter Go and on a local tag, and the project the
// description alone differs in (an import before descriptions were carried:
// no comment on either declaration).
func aoiDescribed(t *testing.T) (up, proj string) {
	t.Helper()
	up = splitAOIUpload(t)
	const par = `<Parameter Name="Go" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="true" Visible="true" ExternalAccess="Read/Write">`
	up = editUpload(t, up, par, par+"\n<Description>\n<![CDATA[Go input\nof the pulse]]>\n</Description>")
	up = editUpload(t, up, "<LocalTags/>", `<LocalTags>
<LocalTag Name="Hold" DataType="BOOL" Radix="Decimal" ExternalAccess="None">
<Description>
<![CDATA[Held flag
second line]]>
</Description>
<DefaultData Format="L5K">
<![CDATA[0]]>
</DefaultData>
<DefaultData Format="Decorated">
<DataValue DataType="BOOL" Radix="Decimal" Value="0"/>
</DefaultData>
</LocalTag>
</LocalTags>`)
	return up, ""
}

// oldAOIImport takes the comments off the declarations of the Pulse block in
// the project: what an import that carried no description of them wrote.
func oldAOIImport(t *testing.T, proj string) {
	t.Helper()
	editFile(t, filepath.Join(proj, "lib", "Pulse.ld"), func(s string) string {
		return regexp.MustCompile(`(?s) \(\* (Go input|Held flag).*?\*\)`).ReplaceAllString(s, "")
	})
}

// The project differs from the controller in an Add-On Instruction's
// parameter and local descriptions alone (an old import carried none of them;
// or the description was edited in the project). That stays what it was for
// every way of sending: named, never a refusal and never a reason to send.
func TestLogixAOIDescriptionAloneIsNamedNotSent(t *testing.T) {
	up, _ := aoiDescribed(t)
	named := []string{"NOT sent", "Add-On Instructions", "only their text differs", "Pulse"}
	for variant, change := range map[string]func(t *testing.T, proj string){
		"old import": oldAOIImport,
		"edited": func(t *testing.T, proj string) {
			editProject(t, proj, "lib/Pulse.ld", "(* Go input\n        of the pulse *)", "(* another text *)")
		},
	} {
		change := change
		t.Run(variant, func(t *testing.T) {
			t.Run("deploy onto the upload", func(t *testing.T) {
				proj := importOf(t, up)
				change(t, proj)
				doc, stderr, code := ontoRun(t, proj, up)
				if code != 0 || string(doc) != readText(t, up) {
					t.Errorf("exit %d, or the document changed:\n%s", code, stderr)
				}
				wantAll(t, stderr, named...)
			})
			t.Run("online edit", func(t *testing.T) {
				proj := lineProject(t, up)
				change(t, proj)
				f := newLineController(t, up)
				out, stderr, code := f.edit(proj)
				if code != 0 || len(f.imports) != 0 {
					t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
				}
				wantAll(t, out+stderr, named...)
			})
			t.Run("download", func(t *testing.T) {
				proj := downloadProject(t, up)
				change(t, proj)
				d := newLineDownloader(t, up)
				out, stderr, code := d.deploy(proj, "--download")
				if code != 0 || d.downloads != 0 {
					t.Errorf("exit %d, %d download(s):\n%s%s", code, d.downloads, out, stderr)
				}
				wantAll(t, out+stderr, append(named, "nothing to download")...)
			})
		})
	}
}

// A fresh import of the same export carries the descriptions: nothing differs.
func TestLogixAOIDescriptionFreshImportIsSame(t *testing.T) {
	up, _ := aoiDescribed(t)
	proj := importOf(t, up)
	out, _ := diffAll(t, proj, up)
	for _, l := range itemLines(out, regexp.MustCompile(`(aoi|aoi-param|tag AOI:)\S* ?Pulse`)) {
		if !strings.HasPrefix(l, "SAME") {
			t.Errorf("Pulse differs: %s", l)
		}
	}
	if !strings.Contains(readText(t, filepath.Join(proj, "lib", "Pulse.ld")), "(* Go input\n        of the pulse *)") {
		t.Errorf("the import lacks the parameter's comment:\n%s", readText(t, filepath.Join(proj, "lib", "Pulse.ld")))
	}
}
