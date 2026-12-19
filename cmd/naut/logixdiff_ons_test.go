package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// An upload whose ONS each name a storage bit of their own (testdata
// ons_carry.L5X: a program of three routines, so its tags become controller
// tags, and an Add-On Instruction with the shapes of a real controller's
// upload on invented names) imports with every bit named in its rung's
// header, and `naut logix diff` finds every routine and every storage bit
// SAME: nothing generated, nothing dropped. The import records no
// difference for any of them, so `logix write --onto` keeps nothing of the
// controller's for them (#1953): they are SAME because the project writes
// them back as they are.
func TestLogixDiffONSCarried(t *testing.T) {
	up, _ := filepath.Abs("../../logix/importer/testdata/ons_carry.L5X")
	dir := filepath.Join(t.TempDir(), "proj")
	if out := captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, up}) }); !strings.Contains(out, "4 complete") {
		t.Fatalf("import:\n%s", out)
	}
	var files strings.Builder
	for _, f := range []string{"Line_Edges.ld", "lib/Edger.ld", "tags/logix.yaml"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		files.Write(b)
	}
	// six in the program's routine, the last a one-shot of two contacts
	// (R_TRIG), and four in the block's
	if regexp.MustCompile(`\b(rt|ft|os)_`).MatchString(files.String()) || strings.Count(files.String(), "@logix ONS ") != 10 {
		t.Errorf("want 10 ONS markers and no generated tag:\n%s", files.String())
	}
	if !strings.Contains(files.String(), "Line_Shots_2_trig:R_TRIG() { Line_Count := 1 }") {
		t.Errorf("want the one-shot of two contacts as an R_TRIG:\n%s", files.String())
	}

	rep, out, _ := diffJSON(t, dir, up)
	routines := 0
	for _, it := range rep.Items {
		storage := it.Kind == "tag" && regexp.MustCompile(`^(Line\.(Os\d|Shots)|AOI:Edger\.(pulses|held))$`).MatchString(it.Name)
		if it.Kind == "routine" {
			routines++
		}
		if (it.Kind == "routine" || storage) && it.Verdict != "SAME" {
			t.Errorf("%s %s is %s: %v", it.Kind, it.Name, it.Verdict, it.Details)
		}
		if regexp.MustCompile(`\b(rt|ft|os)_|_trig`).MatchString(it.Name) {
			t.Errorf("a generated tag: %s %s %s", it.Verdict, it.Kind, it.Name)
		}
	}
	if routines != 4 {
		t.Errorf("%d routines compared, want 4:\n%s", routines, out)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "logix-base.json"))
	if err != nil {
		t.Fatal(err)
	}
	var base struct {
		Differing map[string]json.RawMessage `json:"differing"`
	}
	if err := json.Unmarshal(raw, &base); err != nil {
		t.Fatal(err)
	}
	for k := range base.Differing {
		if strings.HasPrefix(k, "routine ") || strings.HasPrefix(k, "aoi ") || regexp.MustCompile(`Os\d|Shots|pulses|held`).MatchString(k) {
			t.Errorf("the import recorded %q as already differing: the write-back would keep the controller's", k)
		}
	}

	// naut check passes the import, and refuses the marker once a routine
	// beside it (another file now) reads the bit.
	if out, code := capture(t, func() int { return runCheck([]string{dir}) }); code != 0 {
		t.Fatalf("check of the import: exit %d\n%s", code, out)
	}
	aux := filepath.Join(dir, "Line_Aux.ld")
	b, err := os.ReadFile(aux)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(aux, []byte(strings.Replace(string(b), "END_LD", "  RUNG extra\n    Line_Os1 ( Line_Out2 )\nEND_LD", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := capture(t, func() int { return runCheck([]string{dir}) }); code == 0 || !strings.Contains(out, "Line_Aux.ld, rung extra also names Line_Os1") || !strings.Contains(out, "[logix/ons-storage]") {
		t.Errorf("check with Line_Os1 read beside its one-shot: exit %d\n%s", code, out)
	}
	// checking the one file as logix write does (--target logix) still
	// reads the project's other program files
	if out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", filepath.Join(dir, "Line_Edges.ld")}) }); code == 0 || !strings.Contains(out, "Line_Aux.ld, rung extra also names Line_Os1") {
		t.Errorf("check of Line_Edges.ld alone: exit %d\n%s", code, out)
	}
	if err := os.WriteFile(aux, b, 0o644); err != nil {
		t.Fatal(err)
	}

	// an alias of the bit, in the tag file, is refused too
	tf := filepath.Join(dir, "tags", "logix.yaml")
	tb, err := os.ReadFile(tf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tf, append(tb, "- { name: Line_SeeOs, role: input, type: BOOL, alias: \"Line_Os1\", logix: { program: \"Line\" } }\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := capture(t, func() int { return runCheck([]string{dir}) }); code == 0 || !strings.Contains(out, "the alias Line_SeeOs names Line_Os1") {
		t.Errorf("check with an alias of Line_Os1: exit %d\n%s", code, out)
	}
}

// A project whose program files sit in subfolders is one project to the
// carried-ONS check, as a flat one is: the manifest at the root governs
// them all, so its aliases and every program file are read whichever
// folder the marker's file is in (recheck M1 of #1975). A marker in a root
// file that holds a library block's instance is refused by a contact in a
// subfolder too.
func TestONSStorageSharedAcrossFolders(t *testing.T) {
	up, _ := filepath.Abs("../../logix/importer/testdata/ons_carry.L5X")
	dir := filepath.Join(t.TempDir(), "proj")
	if out := captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, up}) }); !strings.Contains(out, "4 complete") {
		t.Fatalf("import:\n%s", out)
	}
	edit := func(rel string, fn func(string) string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		b, _ := os.ReadFile(p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(fn(string(b))), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// a/Line_Edges.ld holds the markers; b/Line_Peek.ld is a fourth routine
	if err := os.MkdirAll(filepath.Join(dir, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "Line_Edges.ld"), filepath.Join(dir, "a", "Line_Edges.ld")); err != nil {
		t.Fatal(err)
	}
	const peek = "PROGRAM Line_Peek\nVAR_EXTERNAL\n    Line_Out2 : BOOL;\nEND_VAR\nLD\n  RUNG r0 (* reads nothing of the one-shots *)\n    Line_Out2 ( Line_Out2 )\nEND_LD\nEND_PROGRAM\n"
	edit("b/Line_Peek.ld", func(string) string { return peek })
	edit("nautilus.yaml", func(s string) string {
		s = strings.Replace(s, "program: Line_Edges.ld", "program: a/Line_Edges.ld", 1)
		s = strings.Replace(s, `file: "Line_Edges.ld"`, `file: "a/Line_Edges.ld"`, 1)
		s = strings.Replace(s, "  - program: Line_Aux.ld\n    scan: 10ms\n", "  - program: Line_Aux.ld\n    scan: 10ms\n  - program: b/Line_Peek.ld\n    scan: 10ms\n", 1)
		return strings.Replace(s, `          - { name: Aux, file: "Line_Aux.ld" }`+"\n", `          - { name: Aux, file: "Line_Aux.ld" }`+"\n"+`          - { name: Peek, file: "b/Line_Peek.ld" }`+"\n", 1)
	})
	if out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) }); code != 0 {
		t.Fatalf("check of the moved project: exit %d\n%s", code, out)
	}
	tags, _ := os.ReadFile(filepath.Join(dir, "tags", "logix.yaml"))
	peekSrc, _ := os.ReadFile(filepath.Join(dir, "b", "Line_Peek.ld"))
	edgesSrc, _ := os.ReadFile(filepath.Join(dir, "a", "Line_Edges.ld"))
	auxSrc, _ := os.ReadFile(filepath.Join(dir, "Line_Aux.ld"))
	restore := func() {
		for p, b := range map[string][]byte{"tags/logix.yaml": tags, "b/Line_Peek.ld": peekSrc, "a/Line_Edges.ld": edgesSrc, "Line_Aux.ld": auxSrc} {
			if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(p)), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	alias := func(name, of string) func(string) string {
		return func(s string) string {
			return s + "- { name: " + name + ", role: output, type: BOOL, alias: \"" + of + "\", logix: { program: \"Line\" } }\n"
		}
	}
	extern := func(name string) func(string) string {
		return func(s string) string {
			return strings.Replace(s, "VAR_EXTERNAL\n", "VAR_EXTERNAL\n    "+name+" : BOOL;\n", 1)
		}
	}
	cases := []struct {
		name  string
		edits func()
		check string // the path checked, under dir ("" for dir)
		want  string
	}{
		{"a contact in another folder", func() {
			edit("b/Line_Peek.ld", extern("Line_Os1"))
			edit("b/Line_Peek.ld", func(s string) string {
				return strings.Replace(s, "END_LD", "  RUNG r1 (* reads the bit *)\n    Line_Os1 ( Line_Out2 )\nEND_LD", 1)
			})
		}, "", "Line_Peek.ld, rung r1 also names Line_Os1"},
		{"the same, checking the marker's file alone", func() {
			edit("b/Line_Peek.ld", extern("Line_Os1"))
			edit("b/Line_Peek.ld", func(s string) string {
				return strings.Replace(s, "END_LD", "  RUNG r1 (* reads the bit *)\n    Line_Os1 ( Line_Out2 )\nEND_LD", 1)
			})
		}, "a/Line_Edges.ld", "Line_Peek.ld, rung r1 also names Line_Os1"},
		{"an alias names the storage bit", func() {
			edit("tags/logix.yaml", alias("Line_SeeOs", "Line_Os1"))
		}, "a/Line_Edges.ld", "the alias Line_SeeOs names Line_Os1"},
		{"the storage is an alias", func() {
			edit("tags/logix.yaml", alias("Line_Al", "Line_Lamp"))
			edit("a/Line_Edges.ld", extern("Line_Al"))
			edit("a/Line_Edges.ld", func(s string) string {
				return strings.Replace(s, "@logix ONS Line_Run=Line_Os1 ", "@logix ONS Line_Run=Line_Al ", 1)
			})
		}, "", "Line_Al is an alias of Line_Lamp"},
		{"a marker in a root file that calls a library block, the contact in a subfolder", func() {
			edit("Line_Aux.ld", extern("Line_Os9"))
			edit("Line_Aux.ld", func(s string) string {
				return strings.Replace(s, "END_LD", "  RUNG r4 (* @logix ONS Line_Lamp=Line_Os9 *)\n    +Line_Lamp ( Line_Out1 )\n\n  RUNG r5 (* calls the library block *)\n    Line_Run E1:Edger(Arm := Line_Lamp)\nEND_LD", 1)
			})
			edit("tags/logix.yaml", func(s string) string {
				return s + "- { name: Line_Os9, role: output, type: BOOL, logix: { program: \"Line\" } }\n"
			})
			edit("b/Line_Peek.ld", extern("Line_Os9"))
			edit("b/Line_Peek.ld", func(s string) string {
				return strings.Replace(s, "END_LD", "  RUNG r1 (* reads the bit *)\n    Line_Os9 ( Line_Out2 )\nEND_LD", 1)
			})
		}, "", "Line_Peek.ld, rung r1 also names Line_Os9"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer restore()
			c.edits()
			out, code := capture(t, func() int {
				return runCheck([]string{"--target", "logix", filepath.Join(dir, filepath.FromSlash(c.check))})
			})
			if code == 0 || !strings.Contains(out, c.want) || !strings.Contains(out, "[logix/ons-storage]") {
				t.Errorf("exit %d, want a refusal naming %q:\n%s", code, c.want, out)
			}
		})
	}
	// and naut logix write of the marker's file alone writes nothing; with
	// no contact in b/ it writes
	outL5X := filepath.Join(t.TempDir(), "out.L5X")
	if out, code := capture(t, func() int {
		return runLogixWrite([]string{filepath.Join(dir, "a", "Line_Edges.ld"), "-o", outL5X})
	}); code != 0 {
		t.Fatalf("write of a/Line_Edges.ld with nothing else naming its bits: exit %d\n%s", code, out)
	}
	if _, err := os.Stat(outL5X); err != nil {
		t.Fatalf("write of a/Line_Edges.ld wrote nothing: %v", err)
	}
	if err := os.Remove(outL5X); err != nil {
		t.Fatal(err)
	}
	defer restore()
	cases[0].edits()
	if out, code := capture(t, func() int {
		return runLogixWrite([]string{filepath.Join(dir, "a", "Line_Edges.ld"), "-o", outL5X})
	}); code == 0 {
		t.Errorf("write of a/Line_Edges.ld: exit %d\n%s", code, out)
	}
	if _, err := os.Stat(outL5X); err == nil {
		t.Error("write of a/Line_Edges.ld wrote an L5X")
	}
}
