package pragma

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ld"
)

func TestScanBindsStrictly(t *testing.T) {
	src := `FUNCTION_BLOCK Valve (* @logix revision: "2.1", vendor: Acme, class: Safety *)
VAR_INPUT
  Cmd : BOOL; (* @logix required: false, visible: false, external-access: "Read Only" *)
  (* @logix radix: Hex *)
  Mask : DINT;
  A, B : INT; (* @logix radix: Hex *)
  Gap : INT;

  (* @logix radix: Hex *)

  After : INT;
END_VAR
Name : STRING; (* @logix bogus: 1 *)
Bad : INT; (* @logix radix: Nope *)
Flag : BOOL; (* just a description *)
x := 1; (* @logix radix: Hex *)
END_FUNCTION_BLOCK
`
	fs, errs := Scan(src)
	by := ByLine(fs)
	if f := by[1]; !f.FB || f.Revision != "2.1" || f.Vendor != "Acme" || f.Class != "Safety" {
		t.Errorf("FUNCTION_BLOCK pragma = %+v", f)
	}
	if f := by[3]; f.Required == nil || *f.Required || f.Visible == nil || *f.Visible || f.ExternalAccess != "Read Only" {
		t.Errorf("Cmd pragma = %+v", f)
	}
	if f, ok := by[5]; !ok || f.Radix != "Hex" || f.Line != 4 {
		t.Errorf("a pragma on the line above binds to the declaration: %+v %v", f, ok)
	}
	want := map[int]string{
		6:  "several names",
		9:  "binds to nothing",
		13: "unknown key",
		14: "radix \"Nope\"",
		16: "not a declaration",
	}
	got := map[int]string{}
	for _, e := range errs {
		got[e.Line] = e.Msg
	}
	for line, sub := range want {
		if !strings.Contains(got[line], sub) {
			t.Errorf("line %d error = %q, want it to mention %q (all: %v)", line, got[line], sub, errs)
		}
	}
	if len(errs) != len(want) {
		t.Errorf("%d errors, want %d: %v", len(errs), len(want), errs)
	}
}

func TestScanIgnoresOtherComments(t *testing.T) {
	fs, errs := Scan("VAR\n  x : INT; (* @allow LD001 *)\n  y : INT; // @logixy\nEND_VAR\n")
	if len(fs) != 0 || len(errs) != 0 {
		t.Errorf("found %v %v", fs, errs)
	}
}

func TestScanLeavesTheOlderMarkersAlone(t *testing.T) {
	fs, errs := Scan("VAR\n  S : STRING; (* @logix STRING 20 *)\n  M : DINT; (* @logix MSG.Flags *)\n  (* @logix-merged *)\n  x : INT; (* @logix COPRANGE 0 4 *)\nEND_VAR\n")
	if len(fs) != 0 || len(errs) != 0 {
		t.Errorf("found %v %v", fs, errs)
	}
	// The box an assignment was (logix/writer/box.go).
	for _, m := range []string{"CPT", "CLR", "NEG", "MOD"} {
		if fs, errs := Scan("PROGRAM p\nLD\n  RUNG r0\n    { x := -y (* @logix " + m + " *) }\nEND_LD\nEND_PROGRAM\n"); len(fs) != 0 || len(errs) != 0 {
			t.Errorf("%s: found %v %v", m, fs, errs)
		}
	}
	// A rung kept as Logix text is lang/ld's to read, not an attribute; but
	// only in a RUNG header's first comment, where lang/ld reads it.
	for _, misplaced := range []string{
		"PROGRAM p\nLD\n  RUNG keep (* note *) (* @logix verbatim text: 'A', reason: 'r' *)\nEND_LD\nEND_PROGRAM\n",
		"PROGRAM p\nLD\n  RUNG keep\n    (* @logix verbatim text: 'A', reason: 'r' *)\nEND_LD\nEND_PROGRAM\n",
		"PROGRAM p\nVAR x : INT; (* @logix verbatim text: 'A', reason: 'r' *)\nEND_VAR\nEND_PROGRAM\n",
		// any whitespace between the words, as lang/ld reads them
		"PROGRAM p\nVAR x : INT; (* @logix\tverbatim text: 'A', reason: 'r' *)\nEND_VAR\nEND_PROGRAM\n",
	} {
		if _, errs := Scan(misplaced); len(errs) != 1 || !strings.Contains(errs[0].Msg, "read only as a rung's header comment") {
			t.Errorf("a misplaced verbatim pragma: %v\n%s", errs, misplaced)
		}
	}
	// A rung kept as Logix text is lang/ld's to read, not an attribute.
	for _, sep := range []string{" ", "\t"} {
		fs, errs = Scan("PROGRAM p\nLD\n  RUNG keep (* @logix" + sep + "verbatim text: 'COP(A[0],B[0],1);', reason: 'kept' *)\nEND_LD\nEND_PROGRAM\n")
		if len(fs) != 0 || len(errs) != 0 {
			t.Errorf("a verbatim rung (%q): found %v %v", sep, fs, errs)
		}
	}
	_, errs = Scan("VAR\n  x : INT; (* @logix radix Hex *)\nEND_VAR\n")
	if len(errs) != 1 {
		t.Errorf("a key without a colon is a typo to report: %v", errs)
	}
}

func TestScanRefusesWhatItCannotBindOrNobodyReads(t *testing.T) {
	fb := func(body string) string {
		return "FUNCTION_BLOCK F\nVAR_INPUT\n" + body + "\nEND_VAR\nEND_FUNCTION_BLOCK\n"
	}
	cases := []struct{ name, src, want string }{
		{"two declarations on a line", fb("  A : DINT; B : DINT; (* @logix radix: Hex *)"), "more than one declaration"},
		{"code after a leading pragma", fb("  (* @logix radix: Hex *) A : DINT;\n  B : DINT;"), ""}, // binds to A, fine
		{"code on both sides", fb("  A : DINT; (* @logix radix: Hex *) B : DINT;"), "both sides"},
		{"two pragmas, one declaration", fb("  (* @logix radix: Hex *)\n  A : DINT; (* @logix hidden: true *)"), "second @logix"},
		{"program var", "PROGRAM P\nVAR\n  A : DINT; (* @logix radix: Hex, constant: true *)\nEND_VAR\nEND_PROGRAM\n", ""},
		{"program var, key it does not take", "PROGRAM P\nVAR\n  A : DINT; (* @logix hidden: true *)\nEND_VAR\nEND_PROGRAM\n", "does not apply"},
		{"program var external", "PROGRAM P\nVAR_EXTERNAL\n  A : DINT; (* @logix radix: Hex *)\nEND_VAR\nEND_PROGRAM\n", "tag file's logix: key"},
		{"constant on a block local", "FUNCTION_BLOCK F\nVAR\n  A : DINT; (* @logix constant: true *)\nEND_VAR\nEND_FUNCTION_BLOCK\n", "does not apply"},
		{"var external in a block", "FUNCTION_BLOCK F\nVAR_EXTERNAL\n  A : DINT; (* @logix radix: Hex *)\nEND_VAR\nEND_FUNCTION_BLOCK\n", "does not carry"},
		{"case label", "PROGRAM P\nCASE s OF\n  Idle: x := 1; (* @logix radix: Hex *)\nEND_CASE\nEND_PROGRAM\n", "does not carry"},
		{"mistyped key case", fb("  A : DINT; (* @logix Radix: Hex *)"), "unknown key"},
		{"mistyped key underscore", fb("  A : DINT; (* @logix external_access: None *)"), "unknown key"},
		{"mistyped key x1", fb("  A : DINT; (* @logix x1: 2 *)"), "unknown key"},
		{"bad created-date", "FUNCTION_BLOCK F (* @logix created-date: yesterday *)\nEND_FUNCTION_BLOCK\n", "shape Logix writes"},
		{"bad edited-date", "FUNCTION_BLOCK F (* @logix edited-date: \"2026-01-01\" *)\nEND_FUNCTION_BLOCK\n", "shape Logix writes"},
		{"bad software-revision", "FUNCTION_BLOCK F (* @logix software-revision: \"38.01\" *)\nEND_FUNCTION_BLOCK\n", "v<major>.<minor>"},
		{"header as written", "FUNCTION_BLOCK F (* @logix created-date: \"2026-01-01T00:00:00.000Z\", software-revision: \"v38.01\", edited-by: \"\" *)\nEND_FUNCTION_BLOCK\n", ""},
		{"pre-of a timer", "PROGRAM P\nVAR\n  A : DINT; (* @logix pre-of: t *)\nEND_VAR\nEND_PROGRAM\n", ""},
		{"pre-of an element", "PROGRAM P\nVAR\n  A : DINT; (* @logix pre-of: Ts[2] *)\nEND_VAR\nEND_PROGRAM\n", ""},
		{"pre-of not an instance", "PROGRAM P\nVAR\n  A : DINT; (* @logix pre-of: t.PRE *)\nEND_VAR\nEND_PROGRAM\n", "pre-of"},
		{"bad revision", "FUNCTION_BLOCK F (* @logix revision: abc *)\nEND_FUNCTION_BLOCK\n", "major.minor"},
		{"key not for a local", "FUNCTION_BLOCK F\nVAR\n  A : DINT; (* @logix required: true *)\nEND_VAR\nEND_FUNCTION_BLOCK\n", "does not apply"},
		{"member", "TYPE T : STRUCT\n  A : DINT; (* @logix radix: Hex, hidden: true *)\nEND_STRUCT END_TYPE\n", ""},
		{"wstring literal is not a pragma", "FUNCTION_BLOCK F\nVAR\n  A : WSTRING := \"(* @logix radix: Nope *)\";\nEND_VAR\nEND_FUNCTION_BLOCK\n", ""},
		{"multi-line pragma ending on the declaration", fb("  (* @logix\n  radix: Hex *) A : DINT;"), ""},
	}
	for _, c := range cases {
		_, errs := Scan(c.src)
		if c.want == "" {
			if len(errs) != 0 {
				t.Errorf("%s: unexpected errors %v", c.name, errs)
			}
			continue
		}
		if len(errs) != 1 || !strings.Contains(errs[0].Msg, c.want) {
			t.Errorf("%s: errors = %v, want one mentioning %q", c.name, errs, c.want)
		}
	}
	fs, _ := Scan(fb("  (* @logix radix: Hex *) A : DINT;\n  B : DINT;"))
	if len(fs) != 1 || fs[0].Bind != 3 {
		t.Errorf("a leading pragma with code after it binds to that line, got %+v", fs)
	}
}

// A comment after the pragma does not hide the declaration after both of
// them: the pragma binds to that line, not the next.
func TestScanSkipsCommentsAfterThePragma(t *testing.T) {
	src := "FUNCTION_BLOCK F\nVAR_INPUT\n  (* @logix radix: Hex *) (* note *) A : DINT;\n  B : DINT;\nEND_VAR\nEND_FUNCTION_BLOCK\n"
	fs, errs := Scan(src)
	if len(errs) != 0 || len(fs) != 1 || fs[0].Bind != 3 {
		t.Errorf("want one pragma bound to line 3, got %+v %v", fs, errs)
	}
}

// A one-line STRUCT, or STRUCT inside a string literal, does not leave the
// scanner inside a UDT.
func TestScanStructStateDoesNotStick(t *testing.T) {
	for name, head := range map[string]string{
		"one-line struct": "TYPE T : STRUCT A : DINT; END_STRUCT END_TYPE\n",
		"string literal":  "PROGRAM P\nVAR s : STRING := 'STRUCT'; END_VAR\nEND_PROGRAM\n",
		"struct then end": "TYPE T : STRUCT\n A : DINT;\nEND_STRUCT END_TYPE\n",
	} {
		_, errs := Scan(head + "PROGRAM Q\nVAR_EXTERNAL\n  N : DINT; (* @logix radix: Hex *)\nEND_VAR\nEND_PROGRAM\n")
		if len(errs) != 1 || !strings.Contains(errs[0].Msg, "does not carry") {
			t.Errorf("%s: a VAR_EXTERNAL pragma must still error as unread, got %v", name, errs)
		}
		if pf, perrs := Scan(head + "PROGRAM Q\nVAR\n  N : DINT; (* @logix radix: Hex *)\nEND_VAR\nEND_PROGRAM\n"); len(perrs) != 0 || len(pf) != 1 {
			t.Errorf("%s: a program VAR pragma must be read, got %v %v", name, pf, perrs)
		}
		fs, errs := Scan(head + "FUNCTION_BLOCK F\nVAR_INPUT\n  A : BOOL; (* @logix required: false *)\nEND_VAR\nEND_FUNCTION_BLOCK\n")
		if len(errs) != 0 || len(fs) != 1 {
			t.Errorf("%s: a block parameter pragma must be accepted, got %v %v", name, fs, errs)
		}
	}
}

// The unknown-key message lists the keys the parser takes.
func TestScanUnknownKeyListsEveryKey(t *testing.T) {
	_, errs := Scan("TYPE T : STRUCT\n  A : DINT; (* @logix nope: 1 *)\nEND_STRUCT\nEND_TYPE\n")
	if len(errs) != 1 {
		t.Fatal(errs)
	}
	for _, k := range keyNames {
		if !strings.Contains(errs[0].Msg, k) {
			t.Errorf("message lacks key %s: %s", k, errs[0].Msg)
		}
	}
	// Every key the parser takes is in the list: parse each one.
	for _, k := range keyNames {
		var f Found
		msg := parseBody(k+": x", &f)
		if strings.Contains(msg, "unknown key") {
			t.Errorf("keyNames lists %s but the parser does not know it", k)
		}
	}
}

// Scan reads a comment as the verbatim pragma exactly when lang/ld does
// (ld.IsVerbatim, the one recogniser): a spelling is the pragma in both or
// in neither. Misplaced, the pragma is reported; anything else is not.
func TestScanVerbatimIsLangLDs(t *testing.T) {
	for _, c := range []string{
		"@logix verbatim text: 'A', reason: 'r'",
		"@logix\tverbatim text: 'A', reason: 'r'",
		"@logix\n  verbatim text: 'A', reason: 'r'",
		"@logix\r\nverbatim text: 'A', reason: 'r'",
		"@logix  verbatim\ttext: 'A', reason: 'r'",
		"@LOGIX VERBATIM text: 'A', reason: 'r'",
		"@logix verbatim",
		"@logix VERBATIMtext: 'A', reason: 'r'",
		"@logix verbatims text: 'A', reason: 'r'",
		"@logix verbatm text: 'A', reason: 'r'",
		"@logix radix: Hex",
	} {
		_, errs := Scan("PROGRAM p\nVAR x : INT; (* " + c + " *)\nEND_VAR\nEND_PROGRAM\n")
		misplaced := false
		for _, e := range errs {
			misplaced = misplaced || strings.Contains(e.Msg, "read only as a rung's header comment")
		}
		if want := ld.IsVerbatim(c); misplaced != want {
			t.Errorf("%q: Scan reads it as the verbatim pragma: %v, lang/ld: %v (%v)", c, misplaced, want, errs)
		}
	}
}

// A description with a quote, a line break, a dollar and comment
// delimiters survives the pragma's spelling.
func TestEscapeRoundTrips(t *testing.T) {
	for _, s := range []string{"", "plain", `say "hi"`, "two\nlines\r\n", "cost $5 $$", "a (*nested*) b", "end *) here"} {
		e := Escape(s)
		if strings.Contains(e, "*)") || strings.Contains(e, "(*") || strings.ContainsAny(e, "\n\r") || strings.Contains(strings.ReplaceAll(e, "$\"", ""), "\"") {
			t.Errorf("%q escapes to %q, which can end the comment or the value", s, e)
		}
		if got := Unescape(e); got != s {
			t.Errorf("%q -> %q -> %q", s, e, got)
		}
	}
}

// bit: on a member of a type, the host and the bit; nowhere else.
func TestScanBit(t *testing.T) {
	member := func(p string) string {
		return "TYPE\n  T : STRUCT\n    (* @logix " + p + " *)\n    A : BOOL;\n  END_STRUCT;\nEND_TYPE\n"
	}
	fs, errs := Scan(member(`external-access: "Read Only", bit: ZZZZZZZZZZT_1.7`))
	if len(errs) != 0 || len(fs) != 1 || fs[0].Bit != "ZZZZZZZZZZT_1.7" {
		t.Fatalf("found %v %v", fs, errs)
	}
	if got := fs[0].Text(); got != `@logix external-access: "Read Only", bit: ZZZZZZZZZZT_1.7` {
		t.Errorf("printed back as %s", got)
	}
	for _, bad := range []string{"Host.8", "Host", "Host.", ".1", "Host.12", "Ho st.1", "1Host.1"} {
		if _, errs := Scan(member("bit: " + bad)); len(errs) != 1 || !strings.Contains(errs[0].Msg, "use the host and the bit") {
			t.Errorf("bit: %s: %v", bad, errs)
		}
	}
	if _, errs := Scan("PROGRAM p\nVAR\n  a : BOOL; (* @logix bit: Host.1 *)\nEND_VAR\nEND_PROGRAM\n"); len(errs) != 1 || !strings.Contains(errs[0].Msg, "@logix bit does not apply to a program tag") {
		t.Errorf("on a program's tag: %v", errs)
	}
}

// not-carried: on a block, text as it stands; nowhere else, and not empty.
func TestScanNotCarried(t *testing.T) {
	fs, errs := Scan("(* @logix not-carried: \"H : Sealed1, K : Sealed2[4]\" *)\nFUNCTION_BLOCK B\nEND_FUNCTION_BLOCK\n")
	if len(errs) != 0 || len(fs) != 1 || fs[0].NotCarried != "H : Sealed1, K : Sealed2[4]" {
		t.Fatalf("found %v %v", fs, errs)
	}
	if got := fs[0].Text(); got != `@logix not-carried: "H : Sealed1, K : Sealed2[4]"` {
		t.Errorf("printed back as %s", got)
	}
	for src, want := range map[string]string{
		"(* @logix not-carried: \"\" *)\nFUNCTION_BLOCK B\nEND_FUNCTION_BLOCK\n":          "name the local tags",
		"PROGRAM p\nVAR\n  a : BOOL; (* @logix not-carried: H *)\nEND_VAR\nEND_PROGRAM\n": "does not apply to a program tag",
	} {
		if _, errs := Scan(src); len(errs) != 1 || !strings.Contains(errs[0].Msg, want) {
			t.Errorf("want %q: %v", want, errs)
		}
	}
}

// not-carried on a STRUCT type names the members the import left out; no
// other key is read there, and a member's keys are not read on the type.
func TestPragmaNotCarriedOnAStructType(t *testing.T) {
	src := "TYPE\n  (* @logix not-carried: \"Hm : Hidden1\" *)\n  Holder : STRUCT\n    Id : DINT;\n  END_STRUCT;\nEND_TYPE\n"
	fs, errs := Scan(src)
	if len(errs) != 0 || len(fs) != 1 || fs[0].Kind != "type" || fs[0].NotCarried != "Hm : Hidden1" || fs[0].Bind != 3 {
		t.Fatalf("%+v %v", fs, errs)
	}
	_, errs = Scan(strings.Replace(src, "not-carried: \"Hm : Hidden1\"", "radix: Hex", 1))
	if len(errs) != 1 || !strings.Contains(errs[0].Msg, "does not apply to a STRUCT type") {
		t.Errorf("radix on a type: %v", errs)
	}
}
