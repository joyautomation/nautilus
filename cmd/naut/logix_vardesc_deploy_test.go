package main

import (
	"testing"
)

// An old import kept only the first line of a program tag's description. Its
// project differs from the controller in that description alone, which
// stays what it was for every way of sending: named, never a refusal and
// never a reason to send.
func describedLine(t *testing.T) (up, proj string) {
	t.Helper()
	up = editUpload(t, splitUpload(t), `<Tag Name="T1" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write">`,
		`<Tag Name="T1" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write">`+"\n<Description>\n<![CDATA[Fill timer\nof the line]]>\n</Description>")
	return up, ""
}

func TestLogixDescriptionAloneIsNamedNotSent(t *testing.T) {
	up, _ := describedLine(t)
	old := func(proj string) {
		editProject(t, proj, "Line_Ladder.ld", "(* Fill timer\n        of the line *)", "(* Fill timer *)")
	}
	named := []string{"NOT sent", "tag Line.T1", "only its text differs", `description differs: upload "Fill timer of the line", project "Fill timer"`}
	t.Run("deploy onto the upload", func(t *testing.T) {
		proj := importOf(t, up)
		old(proj)
		doc, stderr, code := ontoRun(t, proj, up)
		if code != 0 || string(doc) != readText(t, up) {
			t.Errorf("exit %d, or the document changed:\n%s", code, stderr)
		}
		wantAll(t, stderr, named...)
	})
	t.Run("online edit", func(t *testing.T) {
		proj := lineProject(t, up)
		old(proj)
		f := newLineController(t, up)
		out, stderr, code := f.edit(proj)
		if code != 0 || len(f.imports) != 0 {
			t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
		}
		wantAll(t, out+stderr, named...)
	})
	t.Run("download", func(t *testing.T) {
		proj := downloadProject(t, up)
		old(proj)
		d := newLineDownloader(t, up)
		out, stderr, code := d.deploy(proj, "--download")
		if code != 0 || d.downloads != 0 {
			t.Errorf("exit %d, %d download(s):\n%s%s", code, d.downloads, out, stderr)
		}
		wantAll(t, out+stderr, append(named, "nothing to download")...)
	})
}
