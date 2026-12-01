package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodesysInfo(t *testing.T) {
	out, code := capture(t, func() int {
		return runCodesys([]string{"info", "../../lang/plcopen/testdata/plain_st.xml"})
	})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	for _, want := range []string{
		"PlainST: written by hand-built 1",
		"2 data types, 3 POUs",
		"POUs by kind: 1 function, 1 functionBlock, 1 program",
		"POUs by language: 3 ST",
		"task Res/Fast: interval T#20ms, priority 1, runs MainInst",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestCodesysInfoCountsVendorContent(t *testing.T) {
	out, code := capture(t, func() int {
		return runCodesys([]string{"info", "../../lang/plcopen/testdata/unknown_adddata.xml"})
	})
	if code != 0 || !strings.Contains(out, "3 vendor addData blocks, kept verbatim") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestCodesysInfoRefusesAnotherFormat(t *testing.T) {
	out, code := capture(t, func() int {
		return runCodesys([]string{"info", "../../lang/l5x/testdata/DemoProgram.L5X"})
	})
	if code != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestCodesysUsage(t *testing.T) {
	if _, code := capture(t, func() int { return runCodesys(nil) }); code != 2 {
		t.Errorf("no args exit %d, want 2", code)
	}
	if _, code := capture(t, func() int { return runCodesys([]string{"nope"}) }); code != 2 {
		t.Errorf("unknown subcommand exit %d, want 2", code)
	}
}

func TestCodesysImportReportOnly(t *testing.T) {
	dir := t.TempDir()
	out, code := capture(t, func() int {
		return runCodesys([]string{"import", "../../lang/plcopen/testdata/plain_graphical.xml"})
	})
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{"2 of 3 POUs", "SFC bodies are not imported yet (#713)", "nothing written"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("the report-only run wrote files")
	}
}

// The point of the importer: what it writes is a project that naut check
// accepts.
func TestCodesysImportWritesACheckableProject(t *testing.T) {
	dir := t.TempDir()
	out, code := capture(t, func() int {
		return runCodesys([]string{"import", "--project", dir, "../../lang/plcopen/testdata/plain_st.xml"})
	})
	if code != 0 {
		t.Fatalf("import exit %d:\n%s", code, out)
	}
	for _, f := range []string{"nautilus.yaml", "Main.st", "lib/Pulse.st", "lib/Scale.st", "lib/codesys_types.st", "lib/codesys_constants.st", "tags/codesys.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
			t.Errorf("not written: %s", f)
		}
	}
	if !strings.Contains(out, "3 of 3 POUs") {
		t.Errorf("report:\n%s", out)
	}
	chk, code := capture(t, func() int { return runCheck([]string{"--render=false", dir}) })
	if code != 0 {
		t.Fatalf("naut check on the imported project exit %d:\n%s", code, chk)
	}
}

// Shapes a first version wrote that naut check then refused, though the
// import said it succeeded.
func TestCodesysImportOfTrickyShapesStillChecks(t *testing.T) {
	const doc = `<project xmlns="http://www.plcopen.org/xml/tc6_0201" xmlns:xhtml="http://www.w3.org/1999/xhtml"><contentHeader name="Tricky"/><types>
<dataTypes><dataType name="Mode"><baseType><enum><values><value name="Off"/><value name="On"/></values></enum></baseType></dataType></dataTypes>
<pous>
<pou name="Ld" pouType="functionBlock"><interface/><body><LD/></body></pou>
<pou name="UsesLd" pouType="program"><interface><localVars><variable name="l"><type><derived name="Ld"/></type></variable></localVars></interface><body><ST><xhtml:p>;</xhtml:p></ST></body></pou>
<pou name="Main" pouType="program"><interface><localVars><variable name="m"><type><derived name="Mode"/></type><initialValue><simpleValue value="Mode.On"/></initialValue></variable></localVars></interface><body><ST><xhtml:p>m := Mode.Off;</xhtml:p></ST></body></pou>
<pou name="main" pouType="program"><interface/><body><ST><xhtml:p>;</xhtml:p></ST></body></pou>
</pous></types><instances><configurations><configuration name="C"><resource name="R"><task name="T" interval="T#10ms"><pouInstance name="a" typeName="Main"/></task></resource></configuration></configurations></instances></project>`
	src := filepath.Join(t.TempDir(), "tricky.xml")
	if err := os.WriteFile(src, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out, code := capture(t, func() int { return runCodesys([]string{"import", "--project", dir, "--name", "x\nevil: 1", src}) })
	if code != 0 {
		t.Fatalf("import exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "2 of 4 POUs") {
		t.Errorf("report:\n%s", out)
	}
	chk, code := capture(t, func() int { return runCheck([]string{"--render=false", dir}) })
	if code != 0 {
		t.Fatalf("naut check on the imported project exit %d:\n%s", code, chk)
	}
}

func TestCodesysImportOfLadderAndFBDChecks(t *testing.T) {
	dir := t.TempDir()
	out, code := capture(t, func() int {
		return runCodesys([]string{"import", "--project", dir, "../../lang/plcopen/testdata/plain_graphical.xml"})
	})
	if code != 0 {
		t.Fatalf("import exit %d:\n%s", code, out)
	}
	for _, f := range []string{"Latch.ld", "Delay.fbd"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("not written: %s", f)
		}
	}
	chk, code := capture(t, func() int { return runCheck([]string{"--render=false", dir}) })
	if code != 0 {
		t.Fatalf("naut check on the imported ladder and FBD exit %d:\n%s", code, chk)
	}
}
