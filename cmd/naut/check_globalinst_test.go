package main

import (
	"strings"
	"testing"
)

// A block a global instance holds, in a library every program composes.
const globalInstLib = `FUNCTION_BLOCK Cnt
VAR_INPUT IN : BOOL; END_VAR
VAR_OUTPUT N : DINT; END_VAR
VAR prev : BOOL; END_VAR
IF IN AND NOT prev THEN N := N + 1; END_IF;
prev := IN;
END_FUNCTION_BLOCK
`

func globalInstProject(manifestExtra, tagLine string) map[string]string {
	return map[string]string{
		"nautilus.yaml": "tasks:\n  - program: a.st\n  - name: b\n    program: b.st\ntags:\n" + tagLine +
			"  - { name: Pulse, role: state, type: BOOL }\n  - { name: Seen, role: state, type: DINT }\n" + manifestExtra,
		"lib/cnt.st": globalInstLib,
		"a.st":       "PROGRAM A\nMix1(IN := Pulse);\nEND_PROGRAM\n",
		"b.st":       "PROGRAM B\nSeen := Mix1.N;\nMix1.IN := FALSE;\nEND_PROGRAM\n",
	}
}

// A state tag of a block type is a global instance: one program calls it,
// another reads an output and writes an input. Both the manifest's type:
// and a GVL's VAR_GLOBAL declare one.
func TestCheckGoldenGlobalInstance(t *testing.T) {
	out, code := checkGolden(t, globalInstProject("", "  - { name: Mix1, role: state, type: Cnt }\n"))
	assertGolden(t, out, code, 0, `naut check: 3 file(s), 0 with errors`)

	files := globalInstProject("", "")
	files["lib/gvl.st"] = "VAR_GLOBAL\n    Mix1 : Cnt;\nEND_VAR\n"
	out, code = checkGolden(t, files)
	assertGolden(t, out, code, 0, `naut check: 4 file(s), 0 with errors`)
}

// A pair carries a global instance in its state image and retain keeps
// one (#1661), declared either way: check accepts both. A pair whose image
// would leave one out is refused (globalInstanceGaps).
func TestCheckGoldenGlobalInstancePairAndRetain(t *testing.T) {
	retained := func(f map[string]string) {
		f["nautilus.yaml"] = strings.Replace(f["nautilus.yaml"], "type: Cnt }", "type: Cnt, retain: true }", 1) + "retain: {}\n"
	}
	for name, edit := range map[string]func(map[string]string){
		"manifest, pair": func(f map[string]string) { f["nautilus.yaml"] += "redundancy: {}\n" },
		"GVL, pair": func(f map[string]string) {
			f["nautilus.yaml"] = strings.Replace(f["nautilus.yaml"], "  - { name: Mix1, role: state, type: Cnt }\n", "", 1) + "redundancy: {}\n"
			f["lib/gvl.st"] = "VAR_GLOBAL\n    Mix1 : Cnt;\nEND_VAR\n"
		},
		"manifest, retained": retained,
		"GVL RETAIN": func(f map[string]string) {
			f["nautilus.yaml"] = strings.Replace(f["nautilus.yaml"], "  - { name: Mix1, role: state, type: Cnt }\n", "", 1) + "retain: {}\n"
			f["lib/gvl.st"] = "VAR_GLOBAL RETAIN\n    Mix1 : Cnt;\nEND_VAR\n"
		},
	} {
		t.Run(name, func(t *testing.T) {
			files := globalInstProject("", "  - { name: Mix1, role: state, type: Cnt }\n")
			edit(files)
			out, code := checkGolden(t, files)
			if code != 0 {
				t.Errorf("exit %d:\n%s", code, out)
			}
		})
	}
}

// What check refuses: a second calling program, an output written by a
// program that does not call it, and a block tag of another role.
func TestCheckGoldenGlobalInstanceRefusals(t *testing.T) {
	tag := "  - { name: Mix1, role: state, type: Cnt }\n"
	for name, c := range map[string]struct {
		edit func(map[string]string)
		want string
	}{
		"two callers": {func(f map[string]string) { f["b.st"] = "PROGRAM B\nMix1(IN := TRUE);\nEND_PROGRAM\n" },
			"global block instance Mix1 is called by program A (task main) and program B (task b)"},
		"output written": {func(f map[string]string) { f["b.st"] = "PROGRAM B\nMix1.N := 0;\nEND_PROGRAM\n" },
			"Mix1.N is an output of the global block instance Mix1; only the program that calls Mix1 writes it"},
		"input role": {func(f map[string]string) {
			f["nautilus.yaml"] = strings.Replace(f["nautilus.yaml"], "role: state, type: Cnt", "role: input, type: Cnt", 1)
		}, "Cnt is a function block — a tag holds a block instance only as role: state"},
	} {
		t.Run(name, func(t *testing.T) {
			files := globalInstProject("", tag)
			c.edit(files)
			out, code := checkGolden(t, files)
			if code != 1 || !strings.Contains(out, c.want) {
				t.Errorf("exit %d:\n%s\nwant %q", code, out, c.want)
			}
		})
	}
}
