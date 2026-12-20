package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An Add-On Instruction's ST body goes back to the controller as its own
// text, as a program's does (#1968): untouched, the import compares SAME in
// `naut logix diff`, comments and parentheses included. The `ENO := TRUE;`
// the import puts ahead of a body that has an EnableOut is not sent, and the
// block's ENO is EnableOut again.

func ownTextLogic(lines ...string) string {
	var b strings.Builder
	b.WriteString("<Routine Name=\"Logic\" Type=\"ST\"><STContent>\n")
	for i, l := range lines {
		fmt.Fprintf(&b, "<Line Number=\"%d\"><![CDATA[%s]]></Line>\n", i, l)
	}
	b.WriteString("</STContent></Routine>")
	return b.String()
}

// ownTextRoundTrip imports the block's export and writes the project back,
// returning the export, what is written, and the diff of the two.
func ownTextRoundTrip(t *testing.T, logic string) (doc string, out []byte, rep *diff.Report) {
	t.Helper()
	doc = strings.Replace(strings.Replace(enoDoc, "@LOGIC@", logic, 1), "@MAIN@", enoMain, 1)
	p := mustImport(t, []byte(doc))
	out, diags, err := writer.Write(string(p.Files["Fill.ld"]), writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v", err, diags)
	}
	rep, err = diff.CompareXML([]byte(doc), out, diff.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return doc, out, rep
}

// aoiBody is the written block's ST text.
func aoiBody(t *testing.T, out []byte) string {
	t.Helper()
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range f.Controller.AOIs {
		for _, r := range a.Routines {
			return strings.TrimSpace(r.Text)
		}
	}
	t.Fatal("no block written")
	return ""
}

func ownTextVerdict(t *testing.T, rep *diff.Report) diff.Item {
	t.Helper()
	for _, it := range rep.Items {
		if it.Kind == "routine" && it.Name == "AOI:Tally/Logic" {
			return it
		}
	}
	t.Fatalf("no AOI:Tally/Logic in the diff: %+v", rep.Items)
	return diff.Item{}
}

func TestSTAOIBodyGoesBackAsItsOwnText(t *testing.T) {
	for _, c := range []struct {
		name  string
		lines []string
	}{
		{"never writes EnableOut", []string{"N := Limit;", "Pass := 1;"}},
		{"writes EnableOut", []string{"N := Limit;", "EnableOut := 0;"}},
		{"writes it in an IF", []string{"IF Limit THEN", "  EnableOut := 0;", "END_IF;"}},
		{"reads EnableOut", []string{"Pass := EnableOut;"}},
		{"an expression", []string{"Pass := N > Limit;"}},
		{"an expression and EnableOut", []string{"N := N + 1;", "IF N > Limit THEN EnableOut := 0; END_IF;", "Pass := N > Limit;"}},
		{"the author's parentheses", []string{"N := (Limit + 1) * 2;", "Pass := ((N > 1));"}},
		{"a comment on the first line", []string{"// scan", "N := Limit;"}},
		{"comments everywhere", []string{"(* head *)", "N := Limit; // same line", "// between", "Pass := N > 1; /* glued */", "// tail"}},
		{"a comment that says ENO", []string{"// ENO follows Limit", "(* the ENO bit *)", "EnableOut := Pass;"}},
		{"blank lines", []string{"N := Limit;", "", "", "Pass := N > 1;"}},
		{"layout", []string{"IF Limit THEN", "    N := 1;", "ELSE", "    N := 2;", "END_IF;"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, out, rep := ownTextRoundTrip(t, ownTextLogic(c.lines...))
			if it := ownTextVerdict(t, rep); it.Verdict != diff.Same {
				t.Errorf("%s: %v\nwritten:\n%s", it.Verdict, it.Details, out)
			}
		})
	}
}

// A body that none of the above shapes: its text goes out line for line.
func TestSTAOIBodyTextIsTheExports(t *testing.T) {
	lines := []string{"(* head *)", "N := N + 1; // count", "IF N > Limit THEN EnableOut := 0; END_IF;"}
	_, out, _ := ownTextRoundTrip(t, ownTextLogic(lines...))
	if got := aoiBody(t, out); got != strings.Join(lines, "\n") {
		t.Errorf("the body is not the export's text:\n%s", got)
	}
}

// What the own text cannot be sent as, the tree's text is, with a warning
// the program's own fallback gives: here a control character in a comment,
// which an L5X file cannot hold.
func TestSTAOIBodyFallsBackToTheTree(t *testing.T) {
	p := enoImport(t, ownTextLogic("// ab", "Pass := N > Limit;"), enoMain)
	lib := strings.Replace(string(p.Files["lib/Tally.st"]), "// ab", "// a\x01b", 1)
	if lib == string(p.Files["lib/Tally.st"]) {
		t.Fatalf("no comment in:\n%s", lib)
	}
	var warns []string
	out, diags, err := writer.Write(string(p.Files["Fill.ld"]), writer.Options{Controller: "Tank", Libs: []string{lib}, ExportDate: "(pinned)", Warn: func(m string) { warns = append(warns, m) }})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if got := aoiBody(t, out); got != "Pass := (N > Limit);" {
		t.Errorf("want the tree's text, got:\n%q", got)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "Tally") {
		t.Errorf("want one logix/st-source warning naming the block, got %q", warns)
	}
}

// The tree's text of a block (Options.TreeSTBlocks) is what a naut wrote
// before bodies went out as their own text, which `naut logix diff` knows an
// upload by (Piece.Older). The old text is a literal here, so a later change
// of the render cannot move both sides.
func TestSTAOITreeTextIsWhatOlderNautsWrote(t *testing.T) {
	p := enoImport(t, ownTextLogic("// c", "N := N + 1;", "IF N > Limit THEN EnableOut := 0; END_IF;", "Pass := N > Limit;"), enoMain)
	out, diags, err := writer.Write(string(p.Files["Fill.ld"]), writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)", TreeSTBlocks: true})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	const older = "N := (N + 1);\nIF (N > Limit) THEN\n  EnableOut := 0;\nEND_IF;\nPass := (N > Limit);"
	if got := aoiBody(t, out); got != older {
		t.Errorf("tree text\n got %q\nwant %q", got, older)
	}
}
