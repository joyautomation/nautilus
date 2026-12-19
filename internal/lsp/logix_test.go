//go:build !js

package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const logixTargetSection = `target:
  logix:
    controller: TP
`

// A TP instance: the type is outside the v1 subset (line 7) and so is the
// block its rung runs (line 10, the rung).
const logixTP = `PROGRAM Main
VAR_EXTERNAL
    Go  : BOOL;
    Out : BOOL;
END_VAR
VAR
    pulse : TP;
END_VAR
LD
  RUNG one (* a pulse on Go *)
    Go pulse:TP(PT := T#500MS) ( Out )
END_LD
END_PROGRAM
`

func logixOnly(diags []Diagnostic) []Diagnostic {
	var out []Diagnostic
	for _, d := range diags {
		if d.Source == logixSource {
			out = append(out, d)
		}
	}
	return out
}

// The squiggles `naut check` reports for a Logix project, on the lines it
// reports them, with the rule in the Problems panel.
func TestLogixTargetRulesInTheEditor(t *testing.T) {
	root := writeLogixProject(t, logixManifest+logixTargetSection, map[string]string{"Main.ld": logixTP})
	_, diags := startSession(t).openAndDiagnose(filepath.Join(root, "Main.ld"), "nautilus-ld")
	if len(diags) != 2 {
		t.Fatalf("got %d diagnostics, want 2: %+v", len(diags), diags)
	}
	for i, want := range []struct {
		line int // 0-based
		rule string
	}{{6, "logix/type"}, {9, "logix/fb"}} {
		d := diags[i]
		if d.Range.Start.Line != want.line || d.Code != want.rule {
			t.Errorf("diagnostic %d = line %d %s, want line %d %s", i, d.Range.Start.Line, d.Code, want.line, want.rule)
		}
		if d.Source != logixSource || d.Severity != SeverityError {
			t.Errorf("diagnostic %d: source %q severity %d", i, d.Source, d.Severity)
		}
		if d.Range.End.Character <= d.Range.Start.Character {
			t.Errorf("diagnostic %d squiggles nothing: %+v", i, d.Range)
		}
	}
}

// Without a target the same program is a fine nautilus program.
func TestLogixRulesOnlyWithTheTarget(t *testing.T) {
	root := writeLogixProject(t, logixManifest, map[string]string{"Main.ld": logixTP})
	_, diags := startSession(t).openAndDiagnose(filepath.Join(root, "Main.ld"), "nautilus-ld")
	if len(diags) != 0 {
		t.Fatalf("no target, got %+v", diags)
	}
}

// A library is checked where a program uses it, not on its own: a type
// library, and a block library in a language the writer does not take.
func TestLogixRulesSkipLibraries(t *testing.T) {
	root := writeLogixProject(t, logixManifest+logixTargetSection, map[string]string{
		"Main.ld":   logixTP,
		"types.st":  "TYPE Pump :\nSTRUCT\n    Run : BOOL;\n    Speed : TIME;\nEND_STRUCT;\nEND_TYPE\n",
		"lib/b.fbd": "FUNCTION_BLOCK Edge\nVAR_INPUT x : BOOL; END_VAR\nVAR_OUTPUT q : BOOL; END_VAR\nVAR t : R_TRIG; END_VAR\nFBD\n  t(CLK := x)\n  q := t.Q\nEND_FBD\nEND_FUNCTION_BLOCK\n",
	})
	s := startSession(t)
	for _, f := range []string{"types.st", "lib/b.fbd"} {
		lang := "nautilus-st"
		if strings.HasSuffix(f, ".fbd") {
			lang = "nautilus-fbd"
		}
		if _, diags := s.openAndDiagnose(filepath.Join(root, filepath.FromSlash(f)), lang); len(diags) != 0 {
			t.Errorf("%s: got %+v", f, diags)
		}
	}
}

// An FBD program is checked by the FBD writer's rules: one in the subset
// is clean, a block Logix FBD lacks is a diagnostic naming it.
func TestLogixRulesCheckAnFBDProgram(t *testing.T) {
	root := writeLogixProject(t, logixManifest+logixTargetSection, map[string]string{
		"Main.fbd": "PROGRAM Main\nVAR_EXTERNAL\n    Go  : BOOL;\n    Out : BOOL;\nEND_VAR\nFBD\n  Out := Go\nEND_FBD\nEND_PROGRAM\n",
		"Lim.fbd":  "PROGRAM Lim\nVAR_EXTERNAL\n    L : REAL;\n    Q : REAL;\nEND_VAR\nFBD\n  Q := LIMIT(0.0, L, 10.0)\nEND_FBD\nEND_PROGRAM\n",
	})
	s := startSession(t)
	if _, diags := s.openAndDiagnose(filepath.Join(root, "Main.fbd"), "nautilus-fbd"); len(diags) != 0 {
		t.Errorf("Main.fbd: got %+v, want none", diags)
	}
	_, diags := s.openAndDiagnose(filepath.Join(root, "Lim.fbd"), "nautilus-fbd")
	if len(diags) != 1 || !strings.Contains(diags[0].Message, "no LIMIT block") {
		t.Fatalf("Lim.fbd: got %+v, want the LIMIT refusal", diags)
	}
}

// Target rules on a file that does not compile are noise: only the compile
// error shows.
func TestLogixRulesWaitForACompile(t *testing.T) {
	broken := strings.Replace(logixTP, "( Out )", "( Missing )", 1)
	root := writeLogixProject(t, logixManifest+logixTargetSection, map[string]string{"Main.ld": broken})
	_, diags := startSession(t).openAndDiagnose(filepath.Join(root, "Main.ld"), "nautilus-ld")
	if len(diags) == 0 {
		t.Fatal("a broken file reported nothing")
	}
	if got := logixOnly(diags); len(got) != 0 {
		t.Fatalf("target rules ran on a broken file: %+v", got)
	}
}

// Adding `target: logix` to the manifest turns the rules on without a
// restart: the manifest cache is keyed on modtime.
func TestLogixTargetCacheInvalidates(t *testing.T) {
	root := writeLogixProject(t, logixManifest, map[string]string{"Main.ld": logixTP})
	prog := filepath.Join(root, "Main.ld")
	if logixTarget(prog) {
		t.Fatal("no target section, but logixTarget is true")
	}
	manifest := filepath.Join(root, "nautilus.yaml")
	if err := os.WriteFile(manifest, []byte(logixManifest+logixTargetSection), 0o644); err != nil {
		t.Fatal(err)
	}
	ahead := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(manifest, ahead, ahead); err != nil {
		t.Fatal(err)
	}
	if !logixTarget(prog) {
		t.Fatal("after adding target: logix, logixTarget is false — cache did not invalidate")
	}
}

// An Add-On Instruction instance's initializer in an FBD routine is written
// as the tag's Data (logix/writer/aoidata.go), so the editor says nothing
// about it: no warning, no error.
func TestLogixFBDAOIInitializerIsQuiet(t *testing.T) {
	lib := "FUNCTION_BLOCK Scaler\nVAR_INPUT\n    Raw : REAL;\n    RawMax : REAL;\nEND_VAR\nVAR_OUTPUT\n    Value : REAL;\nEND_VAR\n    Value := Raw / RawMax;\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM Main\nVAR_EXTERNAL\n    L : REAL;\n    R : REAL;\nEND_VAR\nVAR\n    x : Scaler := (RawMax := 5.0);\nEND_VAR\nFBD\n  x(Raw := L)\n  R := x.Value\nEND_FBD\nEND_PROGRAM\n"
	root := writeLogixProject(t, logixManifest+logixTargetSection, map[string]string{"Main.fbd": src, "lib/scaler.st": lib})
	_, diags := startSession(t).openAndDiagnose(filepath.Join(root, "Main.fbd"), "nautilus-fbd")
	if got := logixOnly(diags); len(got) != 0 {
		t.Fatalf("got %+v, want no logix diagnostic", got)
	}
}

// A Logix warning the project switches off (check: disable:) is not
// squiggled; another rule switched off leaves it on.
func TestLogixWarningSwitchedOffByTheProject(t *testing.T) {
	src := "PROGRAM Main\nVAR\n    a : BOOL;\nEND_VAR\na := PEER_READY();\nEND_PROGRAM\n"
	for _, c := range []struct {
		check string
		want  int
	}{{"", 1}, {"check:\n  disable: [logix/pair-state]\n", 0}, {"check:\n  disable: [logix/restart]\n", 1}} {
		root := writeLogixProject(t, logixManifest+logixTargetSection+c.check, map[string]string{"Main.st": src})
		_, diags := startSession(t).openAndDiagnose(filepath.Join(root, "Main.st"), "nautilus-st")
		got := logixOnly(diags)
		if len(got) != c.want || (c.want == 1 && (got[0].Severity != SeverityWarning || got[0].Code != "logix/pair-state")) {
			t.Errorf("%q: got %+v, want %d logix/pair-state warning", c.check, got, c.want)
		}
	}
}

// A Logix program's own tag is judged by its name there, as naut check does:
// <Program>_<Tag> may be longer than a Logix name.
func TestLogixProgramTagNameInTheEditor(t *testing.T) {
	const tag = "Conveyor_Discharge_Speed_Setpoint_Shift2" // 40 characters
	src := "PROGRAM Line_Main\nVAR_EXTERNAL\n    Line_" + tag + " : DINT;\nEND_VAR\nLine_" + tag + " := 1;\nEND_PROGRAM\n"
	for attrs, want := range map[string]int{`, logix: { program: "Line" }`: 0, "": 1} {
		m := strings.Replace(logixManifest, "tags:\n", "tags:\n  - { name: Line_"+tag+", role: output, type: DINT"+attrs+" }\n", 1)
		if m == logixManifest {
			t.Fatal("the manifest has no tags: to add to")
		}
		root := writeLogixProject(t, m+logixTargetSection, map[string]string{"Main.st": src})
		_, diags := startSession(t).openAndDiagnose(filepath.Join(root, "Main.st"), "nautilus-st")
		if got := logixOnly(diags); len(got) != want || (want == 1 && got[0].Code != "logix/name") {
			t.Errorf("logix key %q: got %+v, want %d logix/name", attrs, got, want)
		}
	}
}
