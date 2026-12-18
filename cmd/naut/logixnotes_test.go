package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/stmap"
)

// Notes that say the same thing in the same words fold into one line with a
// count and the places; a note that differs in any word stays on its own
// line, so what a note says is never only behind --verbose.
func TestImportNotesFoldOnlyTheSame(t *testing.T) {
	var notes []importer.Note
	for i := 0; i < 20; i++ {
		owner := "Main/Calc"
		if i%2 == 1 {
			owner = "AOI:Fmt"
		}
		notes = append(notes, importer.Note{Owner: owner, Rung: -1, Reason: "st-string", Text: "DTOS is written as DINT_TO_STRING. " + stmap.NotMeasured})
	}
	notes = append(notes, importer.Note{Owner: "Main/Calc", Rung: -1, Reason: "st-string", Text: "STOD is written as x. On text: nautilus faults the scan; " + stmap.NotMeasured})
	notes = append(notes, importer.Note{Owner: "Main/Calc", Rung: 3, Reason: "st-string", Text: "rung " + stmap.NotMeasured})

	got := projectNoteLines(notes, false)
	if len(got) != 2 {
		t.Fatalf("%d lines, want 2:\n%s", len(got), strings.Join(got, "\n"))
	}
	for _, want := range []string{"DTOS is written as", "20 times", "Main/Calc, AOI:Fmt", "--verbose"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("folded line lacks %q: %s", want, got[0])
		}
	}
	if !strings.Contains(got[1], "STOD") || !strings.Contains(got[1], "faults the scan") {
		t.Errorf("the note that faults is not on its own line: %s", got[1])
	}
	if all := projectNoteLines(notes, true); len(all) != 21 {
		t.Errorf("--verbose gives %d lines, want 21", len(all))
	}
}

// stringsTwice is the strings fixture with its Add-On Instruction twice
// (as Reporter and Reporter2), so the import's notes repeat.
func stringsTwice(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "logix", "importer", "testdata", "strings.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	const end = "</AddOnInstructionDefinition>"
	a := strings.Index(s, `<AddOnInstructionDefinition Name="Reporter"`)
	b := strings.Index(s[a:], end) + a + len(end)
	if a < 0 || b < a {
		t.Fatal("fixture has no Reporter")
	}
	s = s[:b] + "\n" + strings.Replace(s[a:b], `Name="Reporter"`, `Name="Reporter2"`, 1) + s[b:]
	up := filepath.Join(t.TempDir(), "strings2.L5X")
	if err := os.WriteFile(up, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return up
}

func importOut(t *testing.T, args ...string) string {
	t.Helper()
	var out string
	captureStderr(t, func() int {
		out = captureStdout(t, func() int { return runLogixImport(args) })
		return 0
	})
	return out
}

// Through the import command: the default output keeps every instruction's
// name, the type's name and "faults the scan" while it folds what repeats;
// --verbose lists every note; the deploy keys line is printed.
func TestImportCommandNotes(t *testing.T) {
	up := stringsTwice(t)
	def := importOut(t, "--project", filepath.Join(t.TempDir(), "p"), up)
	for _, want := range []string{"CONCAT", "DTOS", "STOD", "STOR", "STRING12", "faults the scan", "2 times", "AOI:Reporter, AOI:Reporter2", "--verbose lists each", "comm-path is needed to deploy"} {
		if !strings.Contains(def, want) {
			t.Errorf("default import output lacks %q:\n%s", want, def)
		}
	}
	verb := importOut(t, "--project", filepath.Join(t.TempDir(), "p"), "--verbose", up)
	if strings.Contains(verb, "lists each") || strings.Count(verb, "AOI:Reporter2: st-size") != 1 {
		t.Errorf("--verbose did not list every note:\n%s", verb)
	}
	if n := strings.Count(verb, "note:"); n <= strings.Count(def, "note:") {
		t.Errorf("--verbose has %d notes, the default %d", n, strings.Count(def, "note:"))
	}
}

// The import says which deploy keys it left out, and how to set each, and
// never offers to fill in writes, downloads or serial.
func TestDeployKeysLine(t *testing.T) {
	bare := deployKeysLine(importer.Options{})
	for _, want := range []string{"comm-path is needed to deploy", "--comm-path", "host is for naut logix serve and online edits", "--host", "agent is optional", "NAUTILUS_LOGIXD_URL", "yours to add"} {
		if !strings.Contains(bare, want) {
			t.Errorf("line lacks %q: %s", want, bare)
		}
	}
	set := deployKeysLine(importer.Options{CommPath: "x", Host: "y"})
	if strings.Contains(set, "comm-path is needed") || strings.Contains(set, "host is for") || !strings.Contains(set, "agent is optional") {
		t.Errorf("given keys are listed as missing: %s", set)
	}
}

// A real comment-only pair: an export imported as a project, and the same
// export with a comment added to one rung. diff names the routine and the
// rung's comment, exits 0, and says exit 0 is not "nothing to send". With a
// behaviour change too, it exits 1 and does not say it.
func TestDiffCommentOnlyPair(t *testing.T) {
	src := readText(t, defsUpload)
	proj := importOf(t, defsUpload)
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if out, code := diffAll(t, proj, defsUpload); code != 0 || strings.Contains(out, "only in text") {
		t.Fatalf("the import differs from its upload (exit %d):\n%s", code, out)
	}
	const rung = "<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[XIC(Plan.Steps[0].Done)"
	if !strings.Contains(src, rung) {
		t.Fatal("fixture rung not found")
	}
	commented := strings.Replace(src, rung, "<Rung Number=\"0\" Type=\"N\">\n<Comment>\n<![CDATA[count the finished step]]>\n</Comment>\n<Text>\n<![CDATA[XIC(Plan.Steps[0].Done)", 1)
	out, code := diffAll(t, proj, write("c.L5X", commented))
	if code != 0 {
		t.Errorf("exit %d, want 0:\n%s", code, out)
	}
	for _, want := range []string{"EQUIVALENT-TEXT", "comment differs", " 0 CHANGED", "1 item differs only in text", "Exit 0 does not mean nothing to send"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	both := strings.Replace(commented, "GT(s1.Out,10.0)", "GT(s1.Out,11.0)", 1)
	if both == commented {
		t.Fatal("fixture rung not found")
	}
	out, code = diffAll(t, proj, write("d.L5X", both))
	if code != 1 || strings.Contains(out, "Exit 0 does not mean") {
		t.Errorf("exit %d, want 1 and no exit-0 sentence:\n%s", code, out)
	}
}
