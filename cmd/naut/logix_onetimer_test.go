package main

import "testing"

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
