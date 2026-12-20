package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// An export that runs one timer on two rungs, its one preset in the tag's
// data, imports and writes back unchanged: the import gives both calls that
// preset, so the writer's refusal of two presets for one timer never meets it.
func TestLogixImportOneTimerOnTwoRungs(t *testing.T) {
	const first = "XIC(Run)GT(Shared,3)OTE(Lamp);"
	const second = "<Rung Number=\"1\" Type=\"N\">\n<Text>\n<![CDATA[XIC(Run)TON(T1,?,?);"
	for name, c := range map[string]struct{ first, second string }{
		"two calls": {"XIC(Run)TON(T1,?,?)XIC(T1.DN)OTE(Lamp);", second},
	} {
		t.Run(name, func(t *testing.T) {
			up := editUpload(t, editUpload(t, splitUpload(t), second, c.second), first, c.first)
			proj := importOf(t, up)
			if out, code := diffAll(t, proj, up); code != 0 {
				t.Errorf("the import differs from its upload (exit %d):\n%s", code, out)
			}
		})
	}
}

// A timer two routine files of a program share is the program's tag, a
// global TON in the tag file: each file is written alone, so the one-preset
// check of each sees one call. A preset other than the tag's init: PT is
// refused by the call; without an init, the two files' renders of the tag
// disagree and the write refuses.
func TestLogixSharedTimerTwoFilesTwoPresets(t *testing.T) {
	const pt = `- { name: Line_T1, role: state, type: TON, init: { PT: 5000 }, logix: { program: "Line" } }`
	for name, c := range map[string]struct{ call, tag, says string }{
		"one preset":       {"T#5S", pt, ""},
		"another preset":   {"T#60S", pt, `Line_T1:TON: preset "T#60S" differs from the init: PT of Line_T1 (5000 ms)`},
		"another, no init": {"T#60S", strings.Replace(pt, "init: { PT: 5000 }, ", "", 1), "Line.T1.PRE is 5000 in routine Line/Ladder and 60000 in routine Line/Manual"},
	} {
		t.Run(name, func(t *testing.T) {
			up := editUpload(t, splitUpload(t), "<![CDATA[XIC(Run)OTE(Lamp);]]>", "<![CDATA[XIC(T1.DN)OTE(Lamp);]]>")
			proj := importOf(t, up)
			editProject(t, proj, "Line_Manual.ld", "Line_T1.Q ( Lamp )", "Run Line_T1:TON(PT := "+c.call+") ( Lamp )")
			editProject(t, proj, "tags/logix.yaml", pt, c.tag)
			var code int
			stderr, _ := captureStderr(t, func() int {
				code = runLogixWrite([]string{"--project", proj, "--onto", up, "-o", filepath.Join(t.TempDir(), "out.L5X")})
				return code
			})
			if code != map[bool]int{true: 0, false: 1}[c.says == ""] || !strings.Contains(stderr, c.says) {
				t.Errorf("exit %d, want %q:\n%s", code, c.says, stderr)
			}
		})
	}
}
