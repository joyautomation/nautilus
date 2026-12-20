package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

func descOutFor(t *testing.T, src string) string {
	t.Helper()
	out, diags, err := Write(src, Options{Program: "P"})
	if err != nil {
		t.Fatalf("%v %v", err, diags)
	}
	return string(out)
}

// A program variable's trailing comment is its tag's description; what the
// import says itself on a declaration is not.
func TestProgramLocalDescriptionIsItsTrailingComment(t *testing.T) {
	src := "PROGRAM P\nVAR\n  Tm : TON; (* fill timer\n     over two lines *)\n  A : BOOL; B : BOOL; (* one comment, two names *)\n  C : DINT; (* " + l5x.NoteMoved + "kept *)\n  D : BOOL; (* " + l5x.NoteOneShot + "S *)\n  E : BOOL;\nEND_VAR\nLD\n  RUNG one\n    A ( B )\nEND_LD\nEND_PROGRAM\n"
	out := descOutFor(t, src)
	for _, want := range []string{
		`<Tag Name="Tm" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write">` + "\n<Description>\n<![CDATA[fill timer\nover two lines]]>",
		`<Tag Name="C"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the write lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"one comment, two names", l5x.NoteOneShot} {
		if strings.Contains(out, not) {
			t.Errorf("the write has %q:\n%s", not, out)
		}
	}
	if !strings.Contains(out, "<![CDATA[kept]]>") {
		t.Errorf("a moved tag's own description is lost:\n%s", out)
	}
}

// A /* */ comment is a description like a (* *) one, and ends where it ends;
// a comment inside a declaration is none, nor is a VAR_EXTERNAL one (the
// tag file owns that description).
func TestProgramLocalDescriptionCommentForms(t *testing.T) {
	src := "PROGRAM P\nVAR\n  A : BOOL; /* c style */\n  A2 : BOOL := (* initcmt *) TRUE;\n  A3 : (* midcmt *) BOOL;\n  A4 : BOOL := TRUE (* notecmt *);\n  A5 : BOOL; /* two\n   lines */\nEND_VAR\nVAR_EXTERNAL\n  Go : BOOL; (* ext note *)\nEND_VAR\nLD\n  RUNG one\n    Go ( A )\nEND_LD\nEND_PROGRAM\n"
	out := descOutFor(t, src)
	if !strings.Contains(out, "<![CDATA[c style]]>") || !strings.Contains(out, "<![CDATA[two\nlines]]>") {
		t.Errorf("a /* */ description is lost:\n%s", out)
	}
	for _, not := range []string{"initcmt", "midcmt", "notecmt", "ext note"} {
		if strings.Contains(out, not) {
			t.Errorf("the write has %q:\n%s", not, out)
		}
	}
}
