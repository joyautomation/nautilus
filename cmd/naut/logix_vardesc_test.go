package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A program tag's description is its declaration's trailing comment, every
// line of it: the import writes it, the write gives it back, and the diff
// of the untouched import says SAME (before, a TIMER, a COUNTER or any other
// program local lost it, and the comment kept only its first line).

func descTag(name, typ, desc string) string {
	var tag string
	switch typ {
	case "TIMER", "COUNTER":
		tag = lostPlain(name, typ, 2000, 0)
	case "BOOL":
		tag = fmt.Sprintf(lostBool, name)
	default:
		tag = fmt.Sprintf(lostDint, name)
	}
	return strings.Replace(tag, `ExternalAccess="Read/Write">`, `ExternalAccess="Read/Write"><Description><![CDATA[`+desc+`]]></Description>`, 1)
}

var descRungs = map[string]string{
	"TIMER":   "XIC(Go)TON(Tx,?,?);",
	"COUNTER": "XIC(Go)CTU(Tx,?,?);",
	"BOOL":    "XIC(Go)OTE(Tx);",
	"DINT":    "XIC(Go)MOV(5,Tx);",
}

// tagLines are the diff's lines for the tag Tx, with what follows each.
func tagLines(out string) []string {
	var got []string
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		if regexp.MustCompile(`tag (Main\.)?Tx$`).MatchString(l) {
			x := l
			if i+1 < len(lines) && strings.HasPrefix(lines[i+1], "    ") {
				x += " " + strings.TrimSpace(lines[i+1])
			}
			got = append(got, x)
		}
	}
	return got
}

func TestLogixProgramTagDescriptionIsItsDeclarationsComment(t *testing.T) {
	descs := map[string]string{
		"one line":        "a timer",
		"several lines":   "first line\nsecond line\nthird line",
		"blank line":      "first\n\nthird",
		"quotes":          `say "hi" & <b> 'x'`,
		"nested balanced": "a (* nested *) b\nand (* two\nlines *) more",
		"slashes":         "a // b /* c\nd",
		"names itself":    "Tx runs while Go\nTx again",
	}
	for _, typ := range []string{"TIMER", "COUNTER", "BOOL", "DINT"} {
		for name, d := range descs {
			typ, name, d := typ, name, d
			t.Run(typ+" "+name, func(t *testing.T) {
				proj, up, said := progScopeImport(t, lostL5X(true, descTag("Tx", typ, d), descRungs[typ]))
				if strings.Contains(said, "its description cannot be") {
					t.Errorf("a note where the comment holds it:\n%s", said)
				}
				out, _ := diffAll(t, proj, up)
				for _, l := range tagLines(out) {
					if !strings.HasPrefix(l, "SAME") {
						t.Errorf("the tag differs: %s\n%s", l, out)
					}
				}
				if len(tagLines(out)) == 0 {
					t.Errorf("no line for the tag:\n%s", out)
				}
			})
		}
	}
}

// What a comment cannot hold keeps the first line, as before, and says so.
func TestLogixProgramTagDescriptionACommentCannotHold(t *testing.T) {
	for name, d := range map[string]string{
		"unbalanced close":   "has *) in it",
		"unbalanced open":    "has (* in it",
		"at sign":            "@ first\nsecond",
		"blanks at line end": "first \nsecond",
		"indented line":      "first\n  second",
		"like a note":        "the export's thing\nmore",
		"like a preset note": "DINT milliseconds in the export; feeds a timer preset\nmore",
	} {
		name, d := name, d
		t.Run(name, func(t *testing.T) {
			proj, up, said := progScopeImport(t, lostL5X(true, descTag("Tx", "TIMER", d), descRungs["TIMER"]))
			if n := strings.Count(said, "Tx: its description cannot be a declaration's comment"); n != 1 {
				t.Errorf("%d notes, want one:\n%s", n, said)
			}
			out, _ := diffAll(t, proj, up)
			for _, l := range tagLines(out) {
				if strings.HasPrefix(l, "CHANGED") || strings.HasPrefix(l, "REFUSED") {
					t.Errorf("a description alone must not be more than text: %s", l)
				}
			}
		})
	}
}

func TestLogixProgramTagDescriptionEditedInTheProjectIsWritten(t *testing.T) {
	proj, _, _ := progScopeImport(t, lostL5X(true, descTag("Tx", "TIMER", "old\ntext"), descRungs["TIMER"]))
	ld := filepath.Join(proj, "Main.ld")
	b, _ := os.ReadFile(ld)
	edited := regexp.MustCompile(`(?s)\(\* old\n\s*text \*\)`).ReplaceAllString(string(b), "(* new text\n        over two lines *)")
	if edited == string(b) {
		t.Fatalf("the import has no multi-line comment:\n%s", b)
	}
	os.WriteFile(ld, []byte(edited), 0o644)
	out := filepath.Join(t.TempDir(), "back.L5X")
	if said, code := capture(t, func() int { return runLogix([]string{"write", "-o", out, ld}) }); code != 0 {
		t.Fatalf("write: %d\n%s", code, said)
	}
	got, _ := os.ReadFile(out)
	if !regexp.MustCompile(`<Tag Name="Tx"[^>]*>\s*<Description>\s*<!\[CDATA\[new text\nover two lines\]\]>`).Match(got) {
		t.Errorf("the write lacks the edited description:\n%s", got)
	}
	// Deleting it takes the description away.
	os.WriteFile(ld, []byte(regexp.MustCompile(`(?s) \(\* new text.*?\*\)`).ReplaceAllString(edited, "")), 0o644)
	if said, code := capture(t, func() int { return runLogix([]string{"write", "-o", out, ld}) }); code != 0 {
		t.Fatalf("write: %d\n%s", code, said)
	}
	got, _ = os.ReadFile(out)
	if strings.Contains(string(got), "new text") {
		t.Errorf("the deleted description is still written")
	}
}

// An ST program's locals are described the same way.
func TestLogixSTProgramLocalDescriptionRoundTrips(t *testing.T) {
	src := lostL5X(true, descTag("Tx", "TIMER", "an ST timer\nover two lines")+descTag("Nb", "DINT", "a count"), "XIC(Go)OTE(Out);")
	re := regexp.MustCompile(`(?s)<RLLContent>.*</RLLContent>`)
	src = re.ReplaceAllString(src, `<STContent><Line Number="0"><![CDATA[Nb := Nb + 1;]]></Line></STContent>`)
	src = strings.Replace(src, `Type="RLL"`, `Type="ST"`, 1)
	proj, up, _ := progScopeImport(t, src)
	out, _ := diffAll(t, proj, up)
	if regexp.MustCompile(`description differs`).MatchString(out) {
		t.Errorf("a description differs:\n%s", out)
	}
}
