package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// An ST call that passes an input the instance's own parameter keeps the
// stored value, as a ladder call does: the instance starts at 9, not at the
// parameter's default 4. (Before, the import dropped the value of a Required
// input, and the instance came back at its default.)
func TestStOwnParameterKeepsStoredValue(t *testing.T) {
	doc, diags, err := writer.WriteST(`PROGRAM Main
VAR
  a : Hold := (Count := 9, Level := 7.25);
  Go : BOOL;
  Y : BOOL;
END_VAR
a(Run := Go, Auto := TRUE, Count := a.Count, Level := a.Level);
Y := a.Q;
END_PROGRAM
`, writer.Options{Controller: "C", Libs: []string{heldLib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	p := mustImport(t, doc)
	src := string(p.Files["Main.st"])
	for _, want := range []string{"Count := 9", "Level := 7.25", "Count := a.Count"} {
		if !strings.Contains(src, want) {
			t.Errorf("the import lacks %q:\n%s", want, src)
		}
	}
}

// A left-out pin comes back as it was written: the export without a
// `.TimerEnable := 0` line, and the old one with it, import to ST that
// writes the same lines again. The same inside a block's ST body.
func TestStLeftOutPinRoundTrips(t *testing.T) {
	const lib = "FUNCTION_BLOCK Delay\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nVAR t : TON; END_VAR\nt.IN := Go;\nt(PT := T#1S);\nQ := t.Q;\nEND_FUNCTION_BLOCK\n"
	opts := writer.Options{Controller: "C", Libs: []string{lib}}
	src := "PROGRAM Main\nVAR\n  t : TON;\n  d : Delay;\n  X : BOOL;\n  Y : BOOL;\nEND_VAR\nt.IN := X;\nt(PT := T#1S);\nd(Go := X);\nY := t.Q AND d.Q;\nEND_PROGRAM\n"
	doc, diags, err := writer.WriteST(src, opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	if strings.Contains(string(doc), ".TimerEnable := 0;") {
		t.Fatalf("a left-out IN is written as 0")
	}
	for name, text := range map[string]string{"new": string(doc), "old": strings.Replace(string(doc), "TONR(t);", "t.TimerEnable := 0;\n    TONR(t);", -1)} {
		p := mustImport(t, []byte(text))
		for _, f := range p.Files {
			if strings.Contains(string(f), "t.TimerEnable := 0") && name == "new" {
				t.Errorf("%s: the import adds a 0 line", name)
			}
		}
		// An older naut's 0 stands between the Reset line and the TONR,
		// which no call says: the timer is left as written.
		got := string(p.Files["Main.st"])
		if name == "old" {
			if !strings.Contains(got, "t.TimerEnable := X;") || !strings.Contains(got, "TimerEnable := 0") || timerRefusals(p) == "" {
				t.Errorf("old: want the statements kept and refused:\n%s", got)
			}
			continue
		}
		if !strings.Contains(got, "t.IN := X;") || timerRefusals(p) != "" {
			t.Errorf("new: the import lost the pin's statement:\n%s", got)
		}
		back := opts
		back.Libs = libsOf(p)
		out, diags, err := writer.WriteST(got, back)
		if err != nil || len(diags) > 0 {
			t.Fatalf("write-back: %v %v\n%s", err, diags, got)
		}
		assertSameExport(t, doc, out)
	}
}

func stHeldProject(t *testing.T, body string) string {
	t.Helper()
	doc, diags, err := writer.WriteST("PROGRAM Main\nVAR\n  a : Hold := (Count := 9, Level := 7.25);\n  Go : BOOL;\n  Y : BOOL;\nEND_VAR\n"+body+"\nY := a.Q;\nEND_PROGRAM\n", writer.Options{Controller: "C", Libs: []string{heldLib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	return string(mustImport(t, doc).Files["Main.st"])
}

// Rows of the stored value kept on an ST import: two ST calls of one
// instance with only one passing its own parameter; the instance and the
// parameter spelled in another case.
func TestStOwnParameterRows(t *testing.T) {
	// Only one call passes it: the instance's value is still carried.
	src := stHeldProject(t, "a(Run := Go, Auto := TRUE, Count := 3, Level := a.Level);\na(Run := Go, Auto := TRUE, Count := 3, Level := 1.5);")
	if !strings.Contains(src, "Level := 7.25") || strings.Contains(src, "Count := 9") {
		t.Errorf("two calls, one own parameter (Level): want Level carried, Count not:\n%s", src)
	}
	// Another instance's parameter is a tag like any other: nothing carried.
	src = stHeldProject(t, "a(Run := Go, Auto := TRUE, Count := 3, Level := 1.5);")
	if strings.Contains(src, "Level := 7.25") || strings.Contains(src, "Count := 9") {
		t.Errorf("no own parameter: nothing carried:\n%s", src)
	}
	// Another case of the instance and the parameter.
	src = stHeldProject(t, "A(Run := Go, Auto := TRUE, Count := A.COUNT, Level := a.level);")
	if !strings.Contains(src, "Count := 9") || !strings.Contains(src, "Level := 7.25") {
		t.Errorf("instance and parameter in another case: want both carried:\n%s", src)
	}
}

// The instance called in a ladder routine and in an ST routine of one
// program is shared: the import refuses to split it (sharedInstance), so
// the stored value is not at stake in either routine.
func TestStOwnParameterAlsoInLadder(t *testing.T) {
	doc := writeHeld(t, "PROGRAM P\nVAR\n  a : Hold := (Count := 9);\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r (* x *)\n    a:Hold() ( Y )\nEND_LD\nEND_PROGRAM\n", heldLib)
	doc = []byte(addRoutine(string(doc), stRoutine("Hold(a, 1, 1, a.Count, 2.5);")))
	p := mustImport(t, doc)
	if ld := string(p.Files["P_MainRoutine.ld"]); !strings.Contains(ld, "shared-instance") {
		t.Errorf("the ladder routine does not say the instance is shared:\n%s", ld)
	}
	for name, f := range p.Files {
		if strings.HasSuffix(name, ".st") && strings.Contains(string(f), "Count := 9") {
			t.Errorf("%s carries a value for a shared instance", name)
		}
	}
}

// A call that passes another instance's parameter of the same name
// (`Count := b.Count`) does not carry a's stored value: only a's own
// parameter is the held one.
func TestStOtherInstancesParameterIsNotHeld(t *testing.T) {
	doc, diags, err := writer.WriteST(`PROGRAM Main
VAR
  a : Hold := (Count := 9, Level := 7.25);
  b : Hold := (Count := 5);
  Go : BOOL;
  Y : BOOL;
END_VAR
a(Run := Go, Auto := TRUE, Count := b.Count, Level := a.Level);
Y := a.Q;
END_PROGRAM
`, writer.Options{Controller: "C", Libs: []string{heldLib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	src := string(mustImport(t, doc).Files["Main.st"])
	if strings.Contains(src, "Count := 9") || !strings.Contains(src, "Level := 7.25") {
		t.Errorf("want a's Level carried (its own parameter) and its Count not (b's):\n%s", src)
	}
}
