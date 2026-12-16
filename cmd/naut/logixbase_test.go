package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
)

// watchProject is a project whose program uses Watch alone, in the given
// language; Watch is built on Scaler, and keeps a Pack of its own.
func watchProject(t *testing.T, ext, body string) (proj, program string) {
	t.Helper()
	proj = t.TempDir()
	for name, text := range map[string]string{
		"nautilus.yaml": "name: mini\ntasks:\n  - program: Line" + ext + "\n    scan: 100ms\ntags:\n  - { name: Lvl, role: input, init: 0.0, desc: level }\n  - { name: Lamp, role: output, init: false, desc: lamp }\ntarget:\n  logix: { controller: Mini, program: Line, task: Main }\n",
		"Line" + ext:    "PROGRAM Line\nVAR_EXTERNAL\n  Lvl : REAL;\n  Lamp : BOOL;\nEND_VAR\nVAR\n  w : Watch;\nEND_VAR\n" + body + "END_PROGRAM\n",
		"lib/types.st":  "TYPE\n  Pack : STRUCT\n    n : DINT;\n  END_STRUCT;\nEND_TYPE\n",
		"lib/Scaler.st": "FUNCTION_BLOCK Scaler\nVAR_INPUT Raw : REAL; END_VAR\nVAR_OUTPUT Out : REAL; END_VAR\nOut := Raw * 2.0;\nEND_FUNCTION_BLOCK\n",
		"lib/Watch.st":  "FUNCTION_BLOCK Watch\nVAR_INPUT Value : REAL; END_VAR\nVAR_OUTPUT High : BOOL; END_VAR\nVAR inner : Scaler; seen : Pack; END_VAR\ninner(Raw := Value);\nseen.n := seen.n + 1;\nHigh := inner.Out > 50.0;\nEND_FUNCTION_BLOCK\n",
	} {
		if err := writeUnder(filepath.Join(proj, filepath.FromSlash(name)), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	return proj, filepath.Join(proj, "Line"+ext)
}

// A program that uses a block alone is written with the block and the type
// it is built on, and imported back it is the same project.
func TestLogixWriteHasTheBlockABlockIsBuiltOn(t *testing.T) {
	_, program := watchProject(t, ".st", "w(Value := Lvl);\nLamp := w.High;\n")
	up := filepath.Join(t.TempDir(), "out.L5X")
	said, code := captureStderr(t, func() int { return runLogixWrite([]string{program, "-o", up}) })
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	doc := readText(t, up)
	for _, d := range []string{`<DataType Name="Pack"`, `<AddOnInstructionDefinition Name="Scaler"`, `<AddOnInstructionDefinition Name="Watch"`} {
		if strings.Count(doc, d) != 1 {
			t.Errorf("%s is there %d times", d, strings.Count(doc, d))
		}
	}
	if out, code := diffAll(t, importOf(t, up), up); code != 0 || !strings.Contains(out, "aoi Scaler") || !strings.Contains(out, "udt Pack") {
		t.Errorf("imported back it is another project (exit %d):\n%s", code, out)
	}
}

// An FBD program's declarations are rendered by themselves, with the same
// blocks and types.
func TestLogixFBDDeclarationsHaveTheBlockABlockIsBuiltOn(t *testing.T) {
	proj, _ := watchProject(t, ".fbd", "FBD\n  w(Value := Lvl)\n  Lamp := w.High\nEND_FBD\n")
	p, err := loadLogixProject(proj)
	if err != nil {
		t.Fatal(err)
	}
	pieces, why := logixRender(p, "Line", "MainRoutine", nil, &diff.Options{Refuse: map[string]string{}})
	if why != "" {
		t.Fatal(why)
	}
	for _, pc := range pieces {
		if pc.Part != diff.PartDecls {
			continue
		}
		f, err := l5x.Parse(pc.XML)
		if err != nil {
			t.Fatal(err)
		}
		if a, d := f.Controller.AOIs, f.Controller.DataTypes; len(a) != 2 || a[0].Name != "Scaler" || a[1].Name != "Watch" || len(d) != 1 || d[0].Name != "Pack" {
			t.Errorf("the declarations are %d Add-On Instructions and %d types:\n%s", len(a), len(d), pc.XML)
		}
		return
	}
	t.Error("no declarations are rendered")
}
