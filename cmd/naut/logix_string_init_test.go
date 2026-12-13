package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A string tag's value makes the round trip (#1842): an upload holding
// it in both of Studio's forms (L5K and String) imports to the value,
// the diff reads SAME, and a write of the import, imported again, gives
// the same project.

const strRoundLadder = `PROGRAM Line
VAR
  Esc  : STRING := 'it$'s $$5$R$L';
  Text : STRING := 'pump';
  None : STRING := '';
  Run  : BOOL;
END_VAR
LD
  RUNG r1
    Run ( Run )
  RUNG r2
    Run { Text := Esc }
  RUNG r3
    Run { None := Text }
END_LD
END_PROGRAM
`

// studioStringTag is a controller string tag as Studio exports it: its
// value in the L5K form (padded with $00 to the type's length, a long one
// wrapped before its closing bracket) and in the String form.
func studioStringTag(name, typ string, n int, lit string, length int) string {
	pad := strings.Repeat("$00", n-length)
	return fmt.Sprintf(`<Tag Name="%s" TagType="Base" DataType="%s" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K">
<![CDATA[[%d,'%s%s'
		]]]>
</Data>
<Data Format="String" Length="%d">
<![CDATA['%s']]>
</Data>
</Tag>
`, name, typ, length, lit, pad, length, lit)
}

// stringRoundProject writes strRoundLadder as Studio would upload it (two
// controller strings added) and imports it: the project and the upload.
func stringRoundProject(t *testing.T) (proj, up string) {
	t.Helper()
	src := t.TempDir()
	p := filepath.Join(src, "Line.ld")
	if err := os.WriteFile(p, []byte(strRoundLadder), 0o644); err != nil {
		t.Fatal(err)
	}
	up = filepath.Join(src, "up.L5X")
	var c int
	e, _ := captureStderr(t, func() int {
		captureStdout(t, func() int {
			c = runLogixWrite([]string{p, "-o", up, "--controller", "Mini", "--program", "Line", "--routine", "Main"})
			return c
		})
		return c
	})
	if c != 0 {
		t.Fatalf("write: %d %s", c, e)
	}
	// Studio's shape: each program string's L5K form beside its String
	// form, and two controller strings.
	editFile(t, up, func(s string) string {
		for _, v := range []struct {
			lit string
			n   int
		}{{"it$'s $$5$R$L", 9}, {"pump", 4}} {
			str := fmt.Sprintf("<Data Format=\"String\" Length=\"%d\">\n<![CDATA['%s']]>", v.n, v.lit)
			if !strings.Contains(s, str) {
				t.Fatalf("the write lacks %s:\n%s", str, s)
			}
			s = strings.Replace(s, str, fmt.Sprintf("<Data Format=\"L5K\">\n<![CDATA[[%d,'%s%s']]]>\n</Data>\n", v.n, v.lit, strings.Repeat("$00", 82-v.n))+str, 1)
		}
		ctrl := "<Tags>\n" + studioStringTag("CtrlS", "STRING", 82, "a $41$R$L", 5) + studioStringTag("CtrlQ", "STRING", 82, "q$'$$", 3) + "</Tags>"
		if strings.Count(s, "<Tags/>") != 1 {
			t.Fatalf("want the controller's empty <Tags/> in the upload:\n%s", s)
		}
		return strings.Replace(s, "<Tags/>", ctrl, 1)
	})
	return importOf(t, up), up
}

func TestLogixStringInitRoundTrip(t *testing.T) {
	proj, up := stringRoundProject(t)
	ld, _ := os.ReadFile(filepath.Join(proj, "Line.ld"))
	tags, _ := os.ReadFile(filepath.Join(proj, "tags", "logix.yaml"))
	for _, want := range []string{"Esc  : STRING := 'it$'s $$5$R$N';", "Text : STRING := 'pump';"} {
		if !strings.Contains(string(ld), want) {
			t.Errorf("the import lacks %q:\n%s", want, ld)
		}
	}
	for _, want := range []string{`name: CtrlS`, `init: "a A\r\n"`, `name: CtrlQ`, `init: "q'$"`} {
		if !strings.Contains(string(tags), want) {
			t.Errorf("the tag file lacks %q:\n%s", want, tags)
		}
	}
	out, code := diffAll(t, proj, up)
	if code != 0 {
		t.Errorf("diff exit %d, want 0 (SAME):\n%s", code, out)
	}
	for _, tag := range []string{"tag Line.Esc", "tag Line.Text", "tag Line.None", "tag CtrlS", "tag CtrlQ"} {
		if !regexp.MustCompile(`SAME\s+` + regexp.QuoteMeta(tag) + `\n`).MatchString(out) {
			t.Errorf("%s should read SAME:\n%s", tag, out)
		}
	}
	// The diff takes Studio's L5K as said by the String form only when it
	// is the same text padded with $00: a byte past LEN that is not zero
	// is only in the L5K, so nothing is claimed. A different spelling of
	// the same text ($0D for $R) is the same.
	for name, c := range map[string]struct{ from, to, want string }{
		"a byte past LEN":   {"[5,'a $41$R$L$00", "[5,'a $41$R$LZ", `REFUSED\s+tag CtrlS\n`},
		"a byte at the end": {"$00$00'\n\t\t]]]>\n</Data>\n<Data Format=\"String\" Length=\"5\">", "$00$01'\n\t\t]]]>\n</Data>\n<Data Format=\"String\" Length=\"5\">", `REFUSED\s+tag CtrlS\n`},
		"another LEN":       {"[5,'a $41$R$L$00", "[4,'a $41$R$L$00", `REFUSED\s+tag CtrlS\n`},
		"$0D for $R":        {"<![CDATA['a $41$R$L']]>", "<![CDATA['a $41$0D$0A']]>", `SAME\s+tag CtrlS\n`},
		"other text":        {"<![CDATA['a $41$R$L']]>", "<![CDATA['b $41$R$L']]>", `(REFUSED|CHANGED)\s+tag CtrlS\n`},
		"other L5K text":    {"[5,'a $41$R$L$00", "[5,'b $41$R$L$00", `REFUSED\s+tag CtrlS\n`},
		"$N for $R$L":       {"<![CDATA['a $41$R$L']]>", "<![CDATA['a $41$N']]>", `SAME\s+tag CtrlS\n`},
	} {
		t.Run(name, func(t *testing.T) {
			up2 := filepath.Join(t.TempDir(), "up.L5X")
			b, _ := os.ReadFile(up)
			if !strings.Contains(string(b), c.from) {
				t.Fatalf("the upload lacks %s", c.from)
			}
			os.WriteFile(up2, []byte(strings.Replace(string(b), c.from, c.to, 1)), 0o644)
			out, _ := diffAll(t, proj, up2)
			if !regexp.MustCompile(c.want).MatchString(out) {
				t.Errorf("want %s:\n%s", c.want, out)
			}
		})
	}
	// write -> import gives the same project back.
	out2 := filepath.Join(t.TempDir(), "out.L5X")
	var c int
	e, _ := captureStderr(t, func() int {
		captureStdout(t, func() int {
			c = runLogixWrite([]string{filepath.Join(proj, "Line.ld"), "-o", out2})
			return c
		})
		return c
	})
	if c != 0 {
		t.Fatalf("write of the import: %d %s", c, e)
	}
	proj2 := importOf(t, out2)
	for _, f := range []string{"Line.ld", filepath.Join("tags", "logix.yaml")} {
		a, _ := os.ReadFile(filepath.Join(proj, f))
		b, _ := os.ReadFile(filepath.Join(proj2, f))
		if strings.ReplaceAll(string(a), "up.L5X", "out.L5X") != string(b) {
			t.Errorf("%s differs after write -> import:\n%s\n---\n%s", f, a, b)
		}
	}
}

// A string tag's init: in the tag file is text. Anything else YAML reads
// (a number, a bool, a date, a map) is refused by name: spelled with fmt
// it would not be the value the tag file shows (007 reads 7). The tag
// file says the tag's type, so an edit to its init: alone is caught.
func TestLogixStringInitThatIsNotTextIsRefused(t *testing.T) {
	proj, _ := stringRoundProject(t)
	tf := filepath.Join(proj, "tags", "logix.yaml")
	b, _ := os.ReadFile(tf)
	// The import says the type (#1877), so a hand edit to the init: alone
	// keeps a string tag, refused by name, not a number's tag.
	if !regexp.MustCompile(`name: CtrlQ, role: input, type: STRING, init: "q'\$"`).Match(b) {
		t.Fatalf("the tag file lacks CtrlQ's type and init:\n%s", b)
	}
	for init, kind := range map[string]string{"007": "int", "1.50": "float64", "0x10": "int", "2024-01-01": "time.Time", "{LEN: 1}": "map", "true": "bool"} {
		t.Run(init, func(t *testing.T) {
			os.WriteFile(tf, []byte(strings.Replace(string(b), `init: "q'$"`, "init: "+init, 1)), 0o644)
			var c int
			var o string
			e, _ := captureStderr(t, func() int {
				o = captureStdout(t, func() int {
					c = runLogixWrite([]string{filepath.Join(proj, "Line.ld"), "-o", filepath.Join(t.TempDir(), "out.L5X")})
					return c
				})
				return c
			})
			e += o
			if c == 0 || !strings.Contains(e, "CtrlQ: init: ") || !strings.Contains(e, "is a "+kind) || !strings.Contains(e, "not text") {
				t.Errorf("write: exit %d, want CtrlQ's init: %s (a %s) refused as not text:\n%s", c, init, kind, e)
			}
		})
	}
}
