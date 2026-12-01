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
	for _, want := range []string{"0 of 3 POUs", "LD bodies are not imported yet (#713)", "nothing written"} {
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
