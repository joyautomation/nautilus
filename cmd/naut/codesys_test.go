package main

import (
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
