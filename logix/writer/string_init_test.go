package writer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A string tag's initial value is written in Logix's String form alone
// (#1842). Measured on an emulator: a full download and both partial
// imports keep it, at controller and program scope, full length and with
// $' $$ $R $L $hh escapes, and the String form wins when both forms are
// given. An empty value writes no data, which Logix reads as empty.

const strInitLD = `PROGRAM P
VAR
  Esc  : STRING12 := 'it$'s $$5$R$L';
  Full : STRING12 := 'abcdefghijkl';
  Hex  : STRING := 'a $41 b';
  Long : STRING := 'LONG';
  None : STRING := '';
  Bare : STRING;
  r    : BOOL;
END_VAR
VAR_EXTERNAL
  CtrlS   : STRING;
  CtrlS12 : STRING12;
END_VAR
LD
  RUNG r1 r ( r )
END_LD
END_PROGRAM
`

const strInitLib = "TYPE STRING12 : STRING; (* @logix STRING 12 *) END_TYPE\n"

func strInitOpts() Options {
	return Options{Controller: "C", Program: "P", Libs: []string{strInitLib},
		Tags:  map[string]string{"CtrlS": "STRING", "CtrlS12": "STRING12"},
		Inits: map[string]any{"CtrlS": "it's $5", "CtrlS12": "123456789012"}}
}

// strTagData is the XML between a tag's start and end: its data.
func strTagData(t *testing.T, doc []byte, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<Tag Name="` + regexp.QuoteMeta(name) + `"[^>]*?(/>|>(.*?)</Tag>)`).FindSubmatch(doc)
	if m == nil {
		t.Fatalf("no tag %s:\n%s", name, doc)
	}
	return strings.TrimSpace(string(m[2]))
}

func TestStringInitWrittenInTheStringForm(t *testing.T) {
	long := strings.Repeat("x", 82)
	src := strings.Replace(strInitLD, "'LONG'", "'"+long+"'", 1)
	doc, diags, err := Write(src, strInitOpts())
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	for name, want := range map[string]string{
		"Esc":     "<Data Format=\"String\" Length=\"9\">\n<![CDATA['it$'s $$5$R$L']]>\n</Data>",
		"Full":    "<Data Format=\"String\" Length=\"12\">\n<![CDATA['abcdefghijkl']]>\n</Data>",
		"Hex":     "<Data Format=\"String\" Length=\"5\">\n<![CDATA['a A b']]>\n</Data>",
		"Long":    "<Data Format=\"String\" Length=\"82\">\n<![CDATA['" + long + "']]>\n</Data>",
		"CtrlS":   "<Data Format=\"String\" Length=\"7\">\n<![CDATA['it$'s $$5']]>\n</Data>",
		"CtrlS12": "<Data Format=\"String\" Length=\"12\">\n<![CDATA['123456789012']]>\n</Data>",
		"None":    "",
		"Bare":    "",
	} {
		if got := strTagData(t, doc, name); got != want {
			t.Errorf("tag %s data:\n%s\nwant:\n%s", name, got, want)
		}
	}
	// The reader takes the String form back to the same text.
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, tg := range f.Controller.Tags {
		got[tg.Name] = tg.Value
	}
	for _, p := range f.Controller.Programs {
		for _, tg := range p.Tags {
			got[tg.Name] = tg.Value
		}
	}
	for name, want := range map[string]string{"Esc": "it's $5\r\n", "Full": "abcdefghijkl", "Hex": "a A b", "Long": long, "CtrlS": "it's $5", "CtrlS12": "123456789012"} {
		if got[name] != want {
			t.Errorf("read back %s = %q, want %q", name, got[name], want)
		}
	}
	// Scope: the VARs are program tags, the VAR_EXTERNALs controller tags.
	var ctrl []string
	for _, tg := range f.Controller.Tags {
		ctrl = append(ctrl, tg.Name)
	}
	if c := strings.Join(ctrl, " "); !strings.Contains(c, "CtrlS") || strings.Contains(c, "Esc") {
		t.Errorf("controller tags %s, want CtrlS and CtrlS12 and no program VAR", c)
	}
}

// $' and $$ escape the quote and the dollar; $R and $L are a carriage
// return and a line feed.
func TestLogixStringLit(t *testing.T) {
	for in, want := range map[string]string{
		"":        "''",
		"it's $5": "'it$'s $$5'",
		"a\r\nb":  "'a$R$Lb'",
	} {
		if got := logixStringLit(in); got != want {
			t.Errorf("logixStringLit(%q) = %s, want %s", in, got, want)
		}
	}
}

// A value the tag cannot carry is refused by name, never cut or dropped:
// longer than the type, outside ASCII, or (in a ladder declaration, whose
// value is not folded) not a '…' literal. So is an Add-On Instruction
// local's, whose data is not measured.
func TestStringInitTheTagCannotCarryIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		from, to string
		opts     func(*Options)
		want     string
	}{
		"longer than STRING12": {"'abcdefghijkl'", "'abcdefghijklm'", nil, "Full: initial value \"abcdefghijklm\": 13 characters, longer than STRING12's 12"},
		"longer than STRING":   {"'LONG'", "'" + strings.Repeat("x", 83) + "'", nil, "Long: initial value \"xxx"},
		"not ASCII":            {"'LONG'", "'caf$E9'", nil, "Long: initial value \"café\": a Logix string holds ASCII only"},
		"a tab":                {"'LONG'", "'a$Tb'", nil, "Long: initial value \"a\\tb\": byte $09: a control character other than"},
		"a DEL":                {"'LONG'", "'a$7Fb'", nil, "byte $7F: a control character"},
		"a NUL":                {"'LONG'", "'a$00b'", nil, "byte $00: a control character"},
		"an ESC":               {"'LONG'", "'a$1Bb'", nil, "byte $1B: a control character"},
		"a form feed":          {"'LONG'", "'a$0Cb'", nil, "byte $0C: a control character"},
		"not a literal":        {"'LONG'", "CONCAT('a', 'b')", nil, "Long: initial value CONCAT('a', 'b') is not a '…' string literal"},
		"a WSTRING literal":    {"'LONG'", `"wide"`, nil, `Long: initial value "wide" is not a '…' string literal`},
		"manifest too long":    {"", "", func(o *Options) { o.Inits["CtrlS12"] = "1234567890123" }, "CtrlS12: initial value \"1234567890123\": 13 characters, longer than STRING12's 12"},
		"manifest not ASCII":   {"", "", func(o *Options) { o.Inits["CtrlS"] = "naïve" }, "CtrlS: initial value \"naïve\": a Logix string holds ASCII only"},
	} {
		t.Run(name, func(t *testing.T) {
			src := strInitLD
			if c.from != "" {
				src = strings.Replace(src, c.from, c.to, 1)
			}
			o := strInitOpts()
			if c.opts != nil {
				c.opts(&o)
			}
			_, diags, _ := Write(src, o)
			if len(diags) != 1 || diags[0].Rule != ruleInit || !strings.Contains(diags[0].Message, c.want) {
				t.Errorf("diags %v, want one %s: %s", diags, ruleInit, c.want)
			}
		})
	}
}

func TestStringInitOfAnAOILocalIsRefused(t *testing.T) {
	lib := strInitLib + "FUNCTION_BLOCK Blk\nVAR_INPUT go : BOOL; END_VAR\nVAR buf : STRING := 'ab'; END_VAR\nIF go THEN go := go; END_IF;\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM P\nVAR\n  b1 : Blk;\n  r : BOOL;\nEND_VAR\nLD\n  RUNG r1 r b1(go := r)\nEND_LD\nEND_PROGRAM\n"
	_, diags, _ := Write(src, Options{Controller: "C", Program: "P", Libs: []string{lib}})
	found := false
	for _, d := range diags {
		found = found || d.Rule == ruleInit && strings.Contains(d.Message, "buf: a string starts empty on this target (#1842)")
	}
	if !found {
		t.Errorf("diags %v, want buf's value refused", diags)
	}
}

// A program partial (the offline two-step download) carries a string's
// value; an online edit's partials never do: the value on the controller
// is the plant's (onlineTags).
func TestStringInitOnlyInOfflinePartials(t *testing.T) {
	src := `PROGRAM P
VAR
  Esc : STRING12 := 'it$'s';
  Dst : STRING12;
  r   : BOOL;
END_VAR
VAR_EXTERNAL
  CtrlS : STRING;
  CtrlD : STRING;
END_VAR
LD
  RUNG r1
    r { Dst := Esc }
  RUNG r2
    r { CtrlD := CtrlS }
END_LD
END_PROGRAM
`
	opts := Options{Controller: "C", Program: "P", Routine: "Main", Libs: []string{strInitLib},
		Tags: map[string]string{"CtrlS": "STRING", "CtrlD": "STRING"}, Inits: map[string]any{"CtrlS": "c'$"}}
	part, diags, err := WriteProgramPartial("p.ld", src, opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("WriteProgramPartial: %v %v", err, diags)
	}
	for name, want := range map[string]string{"Esc": "<![CDATA['it$'s']]>", "CtrlS": "<![CDATA['c$'$$']]>"} {
		if got := tagXML(string(part), name); !strings.Contains(got, want) {
			t.Errorf("WriteProgramPartial tag %s =\n%s\nwant its value %s", name, got, want)
		}
	}
	online := map[string][]byte{}
	online["WriteRoutine"], _, err = WriteRoutine("p.ld", src, opts)
	if err != nil {
		t.Fatal(err)
	}
	online["WriteRungs"], _, err = WriteRungs(src, opts)
	if err != nil {
		t.Fatal(err)
	}
	for name, doc := range online {
		for _, tag := range []string{"Esc", "CtrlS"} {
			if got := tagXML(string(doc), tag); got == "" || strings.Contains(got, "<Data") {
				t.Errorf("%s tag %s =\n%s\nwant the tag with no data", name, tag, got)
			}
		}
	}
}

// The ST path: a declaration's value is folded to a literal first (a named
// constant, a typed literal, CONCAT of literals), then written the same
// way. $N is a line feed in nautilus, written $L. A space is a value; ”
// is none.
func TestStringInitFromST(t *testing.T) {
	for decl, want := range map[string]string{
		`v : STRING := 'a$'b$$c$R$N';`:    "<Data Format=\"String\" Length=\"7\">\n<![CDATA['a$'b$$c$R$L']]>\n</Data>",
		`v : STRING := K;`:                "<Data Format=\"String\" Length=\"2\">\n<![CDATA['kk']]>\n</Data>",
		`v : STRING := CONCAT('a', 'b');`: "<Data Format=\"String\" Length=\"2\">\n<![CDATA['ab']]>\n</Data>",
		`v : STRING := ' ';`:              "<Data Format=\"String\" Length=\"1\">\n<![CDATA[' ']]>\n</Data>",
		`v : STRING := '';`:               "",
	} {
		src := "PROGRAM P\nVAR CONSTANT K : STRING := 'kk'; END_VAR\nVAR " + decl + " END_VAR\nv := v;\nEND_PROGRAM\n"
		doc, diags, err := WriteST(src, Options{Controller: "C"})
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: %v %v", decl, err, diags)
			continue
		}
		if got := strTagData(t, doc, "v"); got != want {
			t.Errorf("%s: tag v data:\n%s\nwant:\n%s", decl, got, want)
		}
	}
	// A manifest value of one space is a value too.
	doc, diags, err := Write(strInitLD, func() Options { o := strInitOpts(); o.Inits["CtrlS"] = " "; return o }())
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	if got := strTagData(t, doc, "CtrlS"); got != "<Data Format=\"String\" Length=\"1\">\n<![CDATA[' ']]>\n</Data>" {
		t.Errorf("manifest ' ': tag CtrlS data:\n%s", got)
	}
}

// A string literal left open in a ladder program's declarations (`$'` is
// an escaped quote) is refused by name, not dropped with its tag (#1879).
func TestUnterminatedStringInADeclarationIsRefused(t *testing.T) {
	src := "PROGRAM P\nVAR\n  v : STRING := 'abc$';\n  r : BOOL;\nEND_VAR\nLD\n  RUNG r1\n    r ( r )\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := Write(src, Options{Controller: "C"})
	if err != nil {
		t.Fatal(err)
	}
	if out != nil || len(diags) != 1 || diags[0].Line != 3 || !strings.Contains(diags[0].Message, "line 3:17: unterminated string") {
		t.Fatalf("want one refusal of line 3's string, got %v", diags)
	}
	// An unknown escape too.
	_, diags, _ = Write(strings.Replace(src, "'abc$'", "'a$Qb'", 1), Options{Controller: "C"})
	if len(diags) != 1 || diags[0].Line != 3 {
		t.Fatalf("want one refusal of line 3's $Q, got %v", diags)
	}
	// A comment never closed swallows the declarations after it.
	open := strings.Replace(strings.Replace(src, "'abc$'", "'abc'", 1), "  r : BOOL;", "  r : BOOL; (* spare", 1)
	_, diags, _ = Write(open, Options{Controller: "C"})
	if len(diags) != 1 || !strings.Contains(diags[0].Message, "line 4:13: unterminated block comment") {
		t.Fatalf("want a refusal of line 4's open comment, got %v", diags)
	}
	// Strings in a rung, a comment or a closed init are no business of it.
	ok := strings.Replace(src, "'abc$'", "'it$'s'", 1)
	ok = strings.Replace(ok, "  r : BOOL;", "  r : BOOL; (* don't *)", 1)
	if _, diags, err := Write(ok, Options{Controller: "C"}); err != nil || len(diags) != 0 {
		t.Fatalf("a well-formed program: %v %v", err, diags)
	}
}
