package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
)

// The types and Add-On Instructions no program uses
// (target.logix.definitions). The upload is a controller with one routine
// and two used-by-nothing Add-On Instructions, BatchTotal and LevelWatch (built
// on Scaler, which the program uses), and the types BatchPlan, listed before
// the StepData it is made of, ShortText, and StepData, whose member constant
// is a bit of a hidden one and no name nautilus can write.

const defsUpload = "testdata/logix/unused-definitions.L5X"

func defsProject(t *testing.T) (proj, up string) {
	t.Helper()
	return importOf(t, defsUpload), defsUpload
}

// writeLine runs naut logix write on the project's program: the L5X, ""
// when nothing was written, and what it said.
func writeLine(t *testing.T, proj string) (doc, said string, code int) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out.L5X")
	var stdout string
	said, code = captureStderr(t, func() int {
		c := 0
		stdout = captureStdout(t, func() int {
			c = runLogixWrite([]string{filepath.Join(proj, "Line.ld"), "-o", out})
			return c
		})
		return c
	})
	raw, _ := os.ReadFile(out)
	return string(raw), said + stdout, code
}

// element is the definition of that name in an L5X, byte for byte.
func element(t *testing.T, doc, name string) string {
	t.Helper()
	for _, tag := range []string{"DataType", "AddOnInstructionDefinition"} {
		if m := regexp.MustCompile(`(?s)<` + tag + ` Name="` + name + `".*?</` + tag + `>`).FindString(doc); m != "" {
			return m
		}
	}
	return ""
}

func editOnce(t *testing.T, path, old, new string) {
	t.Helper()
	editFile(t, path, func(s string) string {
		if !strings.Contains(s, old) {
			t.Fatalf("%s has no %q:\n%s", path, old, s)
		}
		return strings.Replace(s, old, new, 1)
	})
}

// refusedBy checks that the write refuses the project, naming each of want,
// and that the diff says REFUSED for item with the same reason.
func refusedBy(t *testing.T, proj, up, item string, want ...string) {
	t.Helper()
	doc, said, code := writeLine(t, proj)
	if code == 0 || doc != "" {
		t.Errorf("the write went through (exit %d):\n%s", code, said)
	}
	out, dcode := diffAll(t, proj, up)
	if dcode != 3 || !regexp.MustCompile(`REFUSED\s+`+item+`\n`).MatchString(out) {
		t.Errorf("the diff (exit %d) does not have %s REFUSED:\n%s", dcode, item, out)
	}
	for _, w := range want {
		if !strings.Contains(said, w) {
			t.Errorf("the write does not say %q:\n%s", w, said)
		}
		if !strings.Contains(out, w) {
			t.Errorf("the diff does not say %q:\n%s", w, out)
		}
	}
}

func TestLogixUnusedDefinitionsGoBackUnchanged(t *testing.T) {
	proj, up := defsProject(t)
	doc, said, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("write: %d\n%s", code, said)
	}
	orig := readText(t, up)
	for _, n := range []string{"BatchPlan", "ShortText", "StepData", "BatchTotal", "LevelWatch"} {
		if want := element(t, orig, n); want == "" || element(t, doc, n) != want {
			t.Errorf("%s is not the upload's:\n%s", n, element(t, doc, n))
		}
		if c := strings.Count(doc, `<DataType Name="`+n+`"`) + strings.Count(doc, `<AddOnInstructionDefinition Name="`+n+`"`); c != 1 {
			t.Errorf("%s is defined %d times", n, c)
		}
	}
	// The written one first, then the carried in the upload's order.
	at := -1
	for _, n := range []string{"BatchPlan", "ShortText", "StepData", "Scaler", "BatchTotal", "LevelWatch"} {
		i := strings.Index(doc, element(t, doc, n))
		if i <= at {
			t.Errorf("%s is out of order", n)
		}
		at = i
	}
	if out, code := diffAll(t, proj, up); code != 0 || !strings.Contains(out, " 0 EQUIVALENT-TEXT, 0 CHANGED") {
		t.Errorf("the import differs from its upload (exit %d):\n%s", code, out)
	}
	checked, _ := defsProject(t)
	if msg, code := checkLogix(t, checked); code != 0 || strings.Contains(msg, "logix/definitions") {
		t.Errorf("naut check is not quiet about an untouched import (exit %d):\n%s", code, msg)
	}
}

func checkLogix(t *testing.T, proj string) (string, int) {
	t.Helper()
	var out string
	said, code := captureStderr(t, func() int {
		c := 0
		out = captureStdout(t, func() int {
			c = runCheck([]string{"--target", "logix", proj})
			return c
		})
		return c
	})
	return out + said, code
}

func TestLogixUnusedDefinitionsImportSaysWhatItKept(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "proj")
	out := captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, defsUpload}) })
	if want := "3 types and 2 Add-On Instructions no program here uses are kept as the controller has them in definitions.L5X; a write or download of the whole project sends them back unchanged\n"; !strings.Contains(out, want) {
		t.Errorf("the import does not say %q:\n%s", want, out)
	}
}

// A definition built on one the program uses. Its stored data holds the
// used one's parameters and local tags, so an edit of that one's logic
// leaves it fitting, and an edit of its shape does not.
func TestLogixUnusedDefinitionBuiltOnAnEditedOne(t *testing.T) {
	proj, up := defsProject(t)
	scaler := filepath.Join(proj, "lib", "Scaler.ld")
	editOnce(t, scaler, "{ Out := Raw * Gain }", "{ Out := Raw + Gain }")
	doc, said, code := writeLine(t, proj)
	if code != 0 || element(t, doc, "LevelWatch") == "" || !strings.Contains(element(t, doc, "Scaler"), "ADD(Raw,Gain,Out)") {
		t.Fatalf("an edit of Scaler's logic alone stops the write (exit %d):\n%s", code, said)
	}

	editOnce(t, scaler, "Gain : REAL := 2.0;", "Gain : REAL := 2.0;\n    Offset : REAL;")
	refusedBy(t, proj, up, "aoi LevelWatch", "LevelWatch goes back as the controller had it, and is built on Scaler, which the project now sends with another shape")
	msg, code := checkLogix(t, proj)
	if code != 0 || !strings.Contains(msg, "warning: a write or download of the whole project would be refused: LevelWatch") || !strings.Contains(msg, "[logix/definitions-refused]") {
		t.Errorf("naut check does not warn of it (exit %d):\n%s", code, msg)
	}
	// A warning, so the project can silence it; the write refuses still.
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string { return s + "check:\n  disable: [logix/definitions-refused]\n" })
	if msg, _ := checkLogix(t, proj); strings.Contains(msg, "LevelWatch") {
		t.Errorf("check: disable: does not silence it:\n%s", msg)
	}
	if _, _, code := writeLine(t, proj); code == 0 {
		t.Error("check: disable: let the write through")
	}
}

// Nothing writes what a carried definition is built on.
func TestLogixUnusedDefinitionWithoutWhatItIsBuiltOn(t *testing.T) {
	proj, up := defsProject(t)
	dropSource(t, proj, "StepData")
	refusedBy(t, proj, up, "udt BatchPlan", "BatchPlan goes back as the controller had it, and is built on StepData, which is no longer sent: no program here uses it, and target.logix.definitions.sources does not list it")
}

// The same two levels down: BatchTotal takes a BatchPlan, which a program
// uses and which is as it was, and that is made of StepData, which is not.
func TestLogixUnusedDefinitionBuiltOnAnEditedOneTwoLevelsDown(t *testing.T) {
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(strings.ReplaceAll(readText(t, defsUpload), "constant", "keep")), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	line := filepath.Join(proj, "Line.ld")
	editOnce(t, line, "    Level : REAL;", "    p1    : BatchPlan;\n    Level : REAL;")
	editOnce(t, line, "( Lamp )\n", "( Lamp )\n\n  RUNG r1\n    GT(p1.Count, 3) ( Lamp )\n")
	editOnce(t, filepath.Join(proj, "lib", "logix_types.st"), "keep : BOOL;", "keep : BOOL;\n    Extra : REAL;")
	refusedBy(t, proj, up, "aoi BatchTotal", "BatchTotal goes back as the controller had it, and is built on StepData, which the project now sends with another shape")
}

// dropSource takes a definition's line out of the manifest's sources:.
func dropSource(t *testing.T, proj, name string) {
	t.Helper()
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		re := regexp.MustCompile(`(?m)^        "?` + name + `"?: "[0-9a-f]*"\n`)
		if !re.MatchString(s) {
			t.Fatalf("no source line of %s:\n%s", name, s)
		}
		return re.ReplaceAllString(s, "")
	})
}

// A definition a program starts to use goes out from its source when that
// comes out as the controller has it, once, and is refused when it does not.
func TestLogixUnusedDefinitionThatBecomesUsed(t *testing.T) {
	use := func(proj string) {
		line := filepath.Join(proj, "Line.ld")
		editOnce(t, line, "    Level : REAL;", "    w1    : LevelWatch;\n    Level : REAL;")
		editOnce(t, line, "( Lamp )\n", "( Lamp )\n\n  RUNG r1\n    w1:LevelWatch(Value := Level)\n")
	}
	// Its local tag of Scaler has a default only the export's packed L5K
	// form holds (Scaler's local Gain), which the source cannot state. That
	// is the only difference, and the source is as imported: the
	// controller's element goes, byte for byte, in the place of the
	// writer's own, and the write says so.
	proj, up := defsProject(t)
	use(proj)
	doc, said, code := writeLine(t, proj)
	kept := element(t, readText(t, defsUpload), "LevelWatch")
	if code != 0 || kept == "" || element(t, doc, "LevelWatch") != kept || strings.Count(doc, `<AddOnInstructionDefinition Name="LevelWatch"`) != 1 {
		t.Fatalf("LevelWatch is not the controller's own (exit %d):\n%s\n%s", code, said, element(t, doc, "LevelWatch"))
	}
	if want := "LevelWatch goes back as the controller had it, not from its source: the two differ only in default data the controller keeps in its packed L5K form"; !strings.Contains(said, want) {
		t.Errorf("the write does not say %q:\n%s", want, said)
	}
	if out, _ := diffAll(t, proj, up); !regexp.MustCompile(`(SAME|EQUIVALENT-TEXT)\s+aoi LevelWatch\n`).MatchString(out) {
		t.Errorf("LevelWatch as the controller had it is not the controller's:\n%s", out)
	}
	// Built on Scaler, which now has another shape: the stored default no
	// longer fits, refused by name.
	editOnce(t, filepath.Join(proj, "lib", "Scaler.ld"), "Gain : REAL := 2.0;", "Gain : REAL := 2.0;\n    Offset : REAL;")
	refusedBy(t, proj, up, "aoi LevelWatch", "LevelWatch is used by a program now, and goes as the controller had it (its source differs only in default data the controller keeps in its packed L5K form), and is built on Scaler")

	up = filepath.Join(t.TempDir(), "up.L5X")
	raw := strings.Replace(readText(t, defsUpload), "Scaler(Inner,Value)GT(Inner.Out,50.0)", "GT(Value,50.0)", 1)
	raw = regexp.MustCompile(`(?s)<LocalTag Name="Inner".*?</LocalTag>\n`).ReplaceAllString(raw, "")
	raw = strings.Replace(raw, "<Dependencies>\n<Dependency Type=\"AddOnInstructionDefinition\" Name=\"Scaler\"/>\n</Dependencies>\n", "", 1)
	if err := os.WriteFile(up, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	proj = importOf(t, up)
	use(proj)
	doc, said, code = writeLine(t, proj)
	if code != 0 || strings.Count(doc, `<AddOnInstructionDefinition Name="LevelWatch"`) != 1 {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	if out, _ := diffAll(t, proj, up); !regexp.MustCompile(`(SAME|EQUIVALENT-TEXT)\s+aoi LevelWatch\n`).MatchString(out) {
		t.Errorf("LevelWatch from its source is not the controller's:\n%s", out)
	}

	proj, up = defsProject(t)
	line := filepath.Join(proj, "Line.ld")
	// BatchPlan's StepData has a member nautilus cannot write (constant_), so
	// a program that uses BatchTotal is refused by the writer itself.
	types := filepath.Join(proj, "lib", "logix_types.st")
	editOnce(t, line, "    Level : REAL;", "    b1    : BatchTotal;\n    p1    : BatchPlan;\n    Level : REAL;")
	editOnce(t, line, "( Lamp )\n", "( Lamp )\n\n  RUNG r1\n    b1:BatchTotal(Plan := p1)\n")
	if doc, said, code := writeLine(t, proj); code == 0 || doc != "" || !strings.Contains(said, "constant_") {
		t.Errorf("exit %d:\n%s", code, said)
	}
	editOnce(t, types, "constant_ : BOOL;", "keep : BOOL;")
	editOnce(t, filepath.Join(proj, "lib", "BatchTotal.ld"), "/Plan.Steps[0].constant_", "/Plan.Steps[0].keep")
	// StepData and BatchTotal are edited now, and the project's own go:
	// BatchPlan was not, and comes out as the controller has it.
	doc, said, code = writeLine(t, proj)
	if code != 0 || !strings.Contains(element(t, doc, "StepData"), `Name="keep"`) || !strings.Contains(element(t, doc, "BatchTotal"), "Plan.Steps[0].keep") {
		t.Errorf("an edited definition a program uses is not the project's (exit %d):\n%s", code, said)
	}
	if out, code := diffAll(t, proj, up); code != 1 || !regexp.MustCompile(`CHANGED\s+udt-member StepData.constant\n`).MatchString(out) {
		t.Errorf("exit %d, want the edit CHANGED:\n%s", code, out)
	}
}

// A definition a program starts to use whose source does come out as the
// controller has it: BatchTotal, with a lone CPT, and StepData, with its BOOLs
// in a hidden SINT. Both go from their source.
func TestLogixUnusedDefinitionUsedAndFaithful(t *testing.T) {
	up := filepath.Join(t.TempDir(), "up.L5X")
	// constant is the one name in the upload nautilus cannot write, and the
	// writer states no Constant of an InOut parameter.
	raw := strings.NewReplacer("constant", "keep", ` Constant="false"/>`, "/>").Replace(readText(t, defsUpload))
	if err := os.WriteFile(up, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	line := filepath.Join(proj, "Line.ld")
	editOnce(t, line, "    Level : REAL;", "    b1    : BatchTotal;\n    p1    : BatchPlan;\n    Level : REAL;")
	editOnce(t, line, "( Lamp )\n", "( Lamp )\n\n  RUNG r1\n    b1:BatchTotal(Plan := p1)\n")
	doc, said, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	if got, want := element(t, doc, "StepData"), element(t, readText(t, up), "StepData"); got != want {
		t.Errorf("StepData is written as\n%s\nwant\n%s", got, want)
	}
	if got := element(t, doc, "BatchTotal"); !strings.Contains(got, "CPT(Total,Total + 1.0)") || strings.Contains(said, "as the controller had it") {
		t.Errorf("BatchTotal does not go from its source with its CPT:\n%s\n%s", said, got)
	}
	out, _ := diffAll(t, proj, up)
	for _, want := range []string{"aoi BatchTotal", "routine AOI:BatchTotal/Logic", "udt StepData", `udt-member StepData\.Done`, `udt-member StepData\.ZZZZZZZZZZStepData1`} {
		if !regexp.MustCompile(`SAME\s+` + want + `\n`).MatchString(out) {
			t.Errorf("the diff does not have %s SAME:\n%s", want, out)
		}
	}
}

// unfaithful is the upload with two definitions whose source does not come
// out as the controller has them: an XPY, which the writer gives back as a
// CPT, and BOOLs in a hidden INT, which no @logix bit states.
func unfaithful(t *testing.T) string {
	t.Helper()
	// constant is the one name in the upload nautilus cannot write.
	doc := strings.ReplaceAll(readText(t, defsUpload), "constant", "keep")
	for _, r := range [][2]string{
		{"CPT(Total,Total + 1.0)", "XPY(Total,1.0,Total)"},
		{`<Member Name="ZZZZZZZZZZStepData1" DataType="SINT"`, `<Member Name="ZZZZZZZZZZStepData1" DataType="INT"`},
	} {
		if !strings.Contains(doc, r[0]) {
			t.Fatalf("the upload has no %s", r[0])
		}
		doc = strings.Replace(doc, r[0], r[1], 1)
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return up
}

// The same definition, not edited, whose source comes out another way.
// Refused by name, and the way round it works.
func TestLogixUnusedDefinitionUsedButNotFaithful(t *testing.T) {
	up := unfaithful(t)
	proj := importOf(t, up)
	line := filepath.Join(proj, "Line.ld")
	editOnce(t, line, "    Level : REAL;", "    b1    : BatchTotal;\n    p1    : BatchPlan;\n    Level : REAL;")
	editOnce(t, line, "( Lamp )\n", "( Lamp )\n\n  RUNG r1\n    b1:BatchTotal(Plan := p1)\n")
	refusedBy(t, proj, up, "aoi BatchTotal", "BatchTotal is used by a program now, and its source here does not come out as the controller has it")
	refusedBy(t, proj, up, "udt StepData", "StepData is used by a program now")
	dropSource(t, proj, "BatchTotal")
	dropSource(t, proj, "StepData")
	if doc, said, code := writeLine(t, proj); code != 0 || element(t, doc, "BatchTotal") == "" {
		t.Errorf("with their lines taken out the project's own do not go (exit %d):\n%s", code, said)
	}
}

// An unused definition whose source was edited: neither copy is sent.
func TestLogixUnusedDefinitionEdited(t *testing.T) {
	proj, up := defsProject(t)
	lib := filepath.Join(proj, "lib", "BatchTotal.ld")
	editOnce(t, lib, "Total + 1.0", "Total + 2.0")
	refusedBy(t, proj, up, "aoi BatchTotal", "BatchTotal is used by no program and its source was edited since the import")
	dropSource(t, proj, "BatchTotal")
	doc, said, code := writeLine(t, proj)
	if code != 0 || element(t, doc, "BatchTotal") != "" || element(t, doc, "LevelWatch") == "" {
		t.Errorf("with its line taken out it is not left off alone (exit %d):\n%s", code, said)
	}
	if out, code := diffAll(t, proj, up); code != 3 || !strings.Contains(out, "NOT-CARRIED     aoi BatchTotal") || !strings.Contains(out, "target.logix.definitions.sources does not list it") {
		t.Errorf("exit %d, want BatchTotal NOT-CARRIED, and why:\n%s", code, out)
	}

	proj, up = defsProject(t)
	if err := os.Remove(filepath.Join(proj, "lib", "BatchTotal.ld")); err != nil {
		t.Fatal(err)
	}
	refusedBy(t, proj, up, "aoi BatchTotal", "BatchTotal is used by no program and its source is gone from the project")

	// Every type shares one file: an edit of one is no edit of another.
	proj, _ = defsProject(t)
	editOnce(t, filepath.Join(proj, "lib", "logix_types.st"), "Count : DINT;", "Count : DINT; (* how many *)")
	if _, said, code := writeLine(t, proj); code == 0 || !strings.Contains(said, "BatchPlan is used by no program") || strings.Contains(said, "StepData is used") || strings.Contains(said, "ShortText is used") {
		t.Errorf("exit %d, want BatchPlan refused and no other type:\n%s", code, said)
	}
}

// A definitions file that is not the import's own is refused, by the write,
// the diff and naut check, never read as far as it goes.
func TestLogixDefinitionsFileIsTheImportsOwn(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(t *testing.T, proj, file string)
		want  string
	}{
		"missing": {func(t *testing.T, _, f string) {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}, "definitions.L5X"},
		"edited": {func(t *testing.T, _, f string) { editOnce(t, f, "Total + 1.0", "Total + 2.0") }, "is not the file naut logix import wrote"},
		"cut short": {func(t *testing.T, _, f string) {
			editFile(t, f, func(s string) string { return s[:len(s)/2] })
		}, "is not the file naut logix import wrote"},
		"a name it lacks": {func(t *testing.T, proj, _ string) {
			editOnce(t, filepath.Join(proj, "nautilus.yaml"), "        ShortText: ", "        LongText: ")
		}, "sources: names LongText, and definitions.L5X has no definition of that name"},
	} {
		t.Run(name, func(t *testing.T) {
			proj, up := defsProject(t)
			c.spoil(t, proj, filepath.Join(proj, "definitions.L5X"))
			doc, said, code := writeLine(t, proj)
			if code == 0 || doc != "" || !strings.Contains(said, c.want) || !strings.Contains(said, "target.logix.definitions") {
				t.Errorf("write exit %d, want %q:\n%s", code, c.want, said)
			}
			if msg, code := checkLogix(t, proj); code == 0 || !strings.Contains(msg, c.want) || !strings.Contains(msg, "[logix/definitions]") {
				t.Errorf("check exit %d, want %q:\n%s", code, c.want, msg)
			}
			if out, code := diffAll(t, proj, up); code != 3 {
				t.Errorf("diff exit %d, want 3:\n%s", code, out)
			}
		})
	}
	// A checkout that makes the line ends CRLF is the same file.
	proj, _ := defsProject(t)
	for _, f := range []string{"definitions.L5X", "lib/BatchTotal.ld", "lib/logix_types.st"} {
		editFile(t, filepath.Join(proj, f), func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") })
	}
	if doc, said, code := writeLine(t, proj); code != 0 || element(t, doc, "BatchTotal") != element(t, readText(t, defsUpload), "BatchTotal") {
		t.Errorf("CRLF line ends: exit %d:\n%s", code, said)
	}
}

// dropDefinitions takes target.logix.definitions out of the manifest.
func dropDefinitions(t *testing.T, proj string) {
	t.Helper()
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		re := regexp.MustCompile(`(?m)^    definitions:\n(?:      .*\n)+`)
		if !re.MatchString(s) {
			t.Fatalf("no definitions: in the manifest:\n%s", s)
		}
		return re.ReplaceAllString(s, "")
	})
}

// A project imported before there was a definitions file works as it did,
// and the diff says how such a definition gets carried.
func TestLogixProjectWithoutDefinitionsWritesAsBefore(t *testing.T) {
	proj, up := defsProject(t)
	dropDefinitions(t, proj)
	doc, said, code := writeLine(t, proj)
	if code != 0 || element(t, doc, "Scaler") == "" || element(t, doc, "BatchTotal") != "" || element(t, doc, "BatchPlan") != "" {
		t.Errorf("exit %d:\n%s", code, said)
	}
	out, code := diffAll(t, proj, up)
	if code != 3 || !strings.Contains(out, "NOT-CARRIED     aoi BatchTotal") || !strings.Contains(out, "naut logix import of a fresh upload keeps it as it is (definitions.L5X)") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	// A type nothing here speaks for reads CHANGED, with the same way out.
	if !regexp.MustCompile(`(?m)^CHANGED\s+udt BatchPlan\n(    .*\n)*    .*keeps it as it is \(definitions.L5X\)`).MatchString(out) {
		t.Errorf("no way out for the type:\n%s", out)
	}
}

// An import of an upload that has none takes the older file away, and only
// one an import wrote.
func TestLogixImportRemovesAnOlderDefinitionsFile(t *testing.T) {
	proj, _ := defsProject(t)
	file := filepath.Join(proj, "definitions.L5X")
	plain := splitUpload(t)
	again := func() {
		captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, plain}) })
	}
	again()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the older definitions file is left: %v", err)
	}
	if err := os.WriteFile(file, []byte("somebody's own"), 0o644); err != nil {
		t.Fatal(err)
	}
	again()
	if readText(t, file) != "somebody's own" {
		t.Error("a file the import did not write is gone")
	}
	// Nor is it written over: the import stops before it writes anything.
	line := filepath.Join(proj, "Line.ld")
	if err := os.WriteFile(line, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	said, code := captureStderr(t, func() int { return runLogixImport([]string{"--project", proj, defsUpload}) })
	if code != 1 || !strings.Contains(said, file+" is not from an import") || readText(t, file) != "somebody's own" || readText(t, line) != "mine" {
		t.Errorf("exit %d, want the import refused and nothing written:\n%s", code, said)
	}
}

// Part of the project that does not render leaves which definitions are
// unused unknown: a write is told so, never handed nothing.
func TestLogixDefinitionsOfAProjectThatDoesNotRender(t *testing.T) {
	proj, _ := defsProject(t)
	editOnce(t, filepath.Join(proj, "Line.ld"), "GT(s1.Out, 10.0)", "NoSuch(s1.Out)")
	m, err := project.ReadManifest(os.DirFS(proj), "")
	if err != nil {
		t.Fatal(err)
	}
	d, err := projectDefinitions(proj, m)
	if err != nil {
		t.Fatal(err)
	}
	if c := d.send(); c == nil || len(c.Definitions) != 0 || !strings.Contains(c.Undecided, "Line.ld") {
		t.Errorf("a write is handed %+v", c)
	}
	// naut check stops at a program with errors; an import that lost a rung
	// has none, and is not written either.
	proj, _ = defsProject(t)
	editOnce(t, filepath.Join(proj, "Line.ld"), "LD\n", "LD\n  // not imported (TND: test): TND()\n")
	if msg, _ := checkLogix(t, proj); !strings.Contains(msg, "warning: a write or download of the whole project would be refused: which definitions of definitions.L5X go back is not known: Line.ld") {
		t.Errorf("naut check does not say it:\n%s", msg)
	}
}

// A carried definition whose source is an import that lost a rung: the
// writer refuses every write of such a project, and the diff says the same.
func TestLogixUnusedDefinitionFromAnIncompleteImport(t *testing.T) {
	proj, up := defsProject(t)
	editOnce(t, filepath.Join(proj, "lib", "BatchTotal.ld"), "LD\n", "LD\n  // not imported (TND: test): TND()\n")
	doc, said, code := writeLine(t, proj)
	if code == 0 || doc != "" || !strings.Contains(said, "BatchTotal is an import that did not carry every rung") {
		t.Errorf("exit %d:\n%s", code, said)
	}
	if out, code := diffAll(t, proj, up); code != 3 || !regexp.MustCompile(`REFUSED\s+aoi BatchTotal\n`).MatchString(out) {
		t.Errorf("exit %d, want BatchTotal REFUSED:\n%s", code, out)
	}
}

// A project of several Logix routines: the carried definitions are decided
// once, so one that a single routine starts to use is not carried beside
// that routine's, and the rest still are.
func TestLogixSplitProgramCarriesUnusedDefinitions(t *testing.T) {
	up := splitAOIUpload(t)
	orig := readText(t, defsUpload)
	spare := strings.ReplaceAll(element(t, orig, "Scaler"), "Scaler", "Spare")
	editFile(t, up, func(s string) string {
		types := "<DataTypes>\n" + element(t, orig, "BatchPlan") + "\n" + element(t, orig, "StepData") + "\n</DataTypes>\n"
		s = strings.Replace(s, "<DataTypes/>\n", types, 1)
		return strings.Replace(s, "</AddOnInstructionDefinitions>", spare+"\n"+element(t, orig, "BatchTotal")+"\n</AddOnInstructionDefinitions>", 1)
	})
	proj := importOf(t, up)
	out, code := diffAll(t, proj, up)
	for _, it := range []string{"udt BatchPlan", "udt StepData", "aoi Spare", "aoi BatchTotal", "routine AOI:BatchTotal/Logic"} {
		if !regexp.MustCompile(`(?m)^SAME\s+` + it + `$`).MatchString(out) {
			t.Errorf("%s is not SAME", it)
		}
	}
	if code != 0 {
		t.Errorf("exit %d:\n%s", code, out)
	}
	// One of the four routines uses Spare now.
	manual := filepath.Join(proj, "Line_Manual.ld")
	editOnce(t, manual, "\nVAR\n", "\nVAR\n    sp : Spare;\n")
	editOnce(t, manual, "END_LD", "\n  RUNG extra\n    sp:Spare(Raw := 1.0)\nEND_LD")
	out, code = diffAll(t, proj, up)
	if !regexp.MustCompile(`(?m)^SAME\s+aoi Spare$`).MatchString(out) || !regexp.MustCompile(`(?m)^SAME\s+aoi BatchTotal$`).MatchString(out) || code != 1 {
		t.Errorf("exit %d, want Spare and BatchTotal SAME and the routine CHANGED:\n%s", code, out)
	}
	// A definition the controller has changed since is the difference of the
	// carried one, not something no render speaks for.
	editOnce(t, up, "Total + 1.0", "Total + 3.0")
	if out, _ := diffAll(t, proj, up); !regexp.MustCompile(`(?m)^CHANGED\s+routine AOI:BatchTotal/Logic$`).MatchString(out) {
		t.Errorf("a change of BatchTotal on the controller is not CHANGED:\n%s", out)
	}
	// A file that cannot be used refuses what it holds, by name.
	if err := os.Remove(filepath.Join(proj, "definitions.L5X")); err != nil {
		t.Fatal(err)
	}
	if out, code := diffAll(t, proj, up); code != 3 || !regexp.MustCompile(`(?m)^REFUSED\s+aoi BatchTotal\n.*target.logix.definitions`).MatchString(out) {
		t.Errorf("exit %d, want BatchTotal REFUSED for its file:\n%s", code, out)
	}
}

// --ignore-values: the values a running controller moved are left out, and
// the output never lets that pass for a whole comparison.
func TestLogixDiffIgnoreValues(t *testing.T) {
	proj, _ := defsProject(t)
	up := filepath.Join(t.TempDir(), "up.L5X")
	raw := readText(t, defsUpload)
	at := strings.Index(raw, `<Tag Name="Level"`)
	moved := strings.Replace(raw[at:], `Value="0.0"`, `Value="7.5"`, 1)
	moved = strings.Replace(moved, "0.00000000e+000", "7.50000000e+000", 1)
	if err := os.WriteFile(up, []byte(raw[:at]+moved), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := diffAll(t, proj, up); code != 1 || strings.Contains(out, "NOT compared") {
		t.Fatalf("with values: exit %d:\n%s", code, out)
	}
	run := func(args ...string) (string, int) {
		code := 0
		out := captureStdout(t, func() int {
			code = runLogixDiff(append(args, "--ignore-values", "--project", proj, up))
			return code
		})
		return out, code
	}
	out, code := run()
	if code != 0 || !strings.Contains(out, "tag values were NOT compared (--ignore-values): 1 tag differs or cannot be compared in its values alone") || !strings.Contains(out, "it is NOT enough before a download") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	out, code = run("--json")
	var rep struct {
		OK             bool `json:"ok"`
		ValuesCompared bool `json:"values_compared"`
		ValuesOnly     *int `json:"values_only"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if code != 0 || !rep.OK || rep.ValuesCompared || rep.ValuesOnly == nil || *rep.ValuesOnly != 1 {
		t.Errorf("exit %d: %+v", code, rep)
	}
	full, _, _ := diffJSON(t, proj, up)
	if !full.ValuesCompared || full.ValuesOnly != nil {
		t.Errorf("a comparison with values says otherwise: %+v", full)
	}
	// The default of an Add-On Instruction's local tag belongs to the
	// definition: no running controller moves it.
	whole := readText(t, up)
	gain := strings.Index(whole, `<LocalTag Name="Gain"`)
	if err := os.WriteFile(up, []byte(whole[:gain]+strings.Replace(strings.Replace(whole[gain:], "2.00000000e+000", "3.00000000e+000", 1), `Value="2.0"`, `Value="3.0"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := run(); code != 1 || !strings.Contains(out, "CHANGED         tag AOI:Scaler.Gain") {
		t.Errorf("a definition's default passes for a value (exit %d):\n%s", code, out)
	}
	if err := os.WriteFile(up, []byte(whole), 0o644); err != nil {
		t.Fatal(err)
	}
	// A difference that is no value stays one.
	editFile(t, up, func(s string) string { return strings.Replace(s, "GT(s1.Out,10.0)", "GT(s1.Out,11.0)", 1) })
	if out, code := run(); code != 1 || !strings.Contains(out, "CHANGED         routine Line/Main") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}
