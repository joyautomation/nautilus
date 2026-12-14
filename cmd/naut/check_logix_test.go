package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// capture runs fn with stdout redirected and returns what it printed.
func capture(t *testing.T, fn func() int) (string, int) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	code := fn()
	w.Close()
	os.Stdout = old
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return sb.String(), code
}

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const cleanLadder = `PROGRAM Main
VAR
    Start : BOOL;
    Stop  : BOOL;
    Run   : BOOL;
END_VAR
LD
  RUNG seal [ Start | Run ] /Stop ( Run )
END_LD
END_PROGRAM
`

const pulseLadder = `PROGRAM Main
VAR
    Start : BOOL;
    Out   : BOOL;
    tp    : TP;
END_VAR
LD
  RUNG pulse
    Start tp:TP(PT := T#1S) ( Out )
END_LD
END_PROGRAM
`

// `naut check --target logix` runs the writer's rules after the compile,
// in the same gcc-style lines, naming the rule — so an editor shows the
// construct the Logix target lacks on the line that introduced it.
func TestCheckTargetLogix(t *testing.T) {
	dir := writeFiles(t, map[string]string{"main.ld": cleanLadder})
	out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) })
	if code != 0 || strings.Contains(out, "logix target") {
		t.Fatalf("clean ladder: exit %d\n%s", code, out)
	}

	dir = writeFiles(t, map[string]string{"main.ld": pulseLadder})
	out, code = capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) })
	if code != 1 {
		t.Fatalf("TP: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "main.ld:8:1: logix target: tp:TP: not in the Logix v1 subset") || !strings.Contains(out, "[logix/fb]") {
		t.Errorf("TP diagnostic missing or unlocated:\n%s", out)
	}

	// Without the target the same file is fine: TP is a nautilus block.
	out, code = capture(t, func() int { return runCheck([]string{dir}) })
	if code != 0 {
		t.Fatalf("no target: exit %d\n%s", code, out)
	}
}

func TestCheckTargetLogixRefusesOtherLanguages(t *testing.T) {
	// An ST program is checked by the ST rules; a construct outside the
	// subset is a located diagnostic, like ladder's.
	dir := writeFiles(t, map[string]string{"calc.st": "PROGRAM Calc\nVAR x : INT; y : INT; END_VAR\nx := MIN(x, y);\nEND_PROGRAM\n"})
	out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) })
	if code != 1 || !strings.Contains(out, "calc.st:3:1: logix target: MIN()") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	// An FBD program is checked by the FBD writer's rules: in the subset
	// it is clean, a block Logix FBD lacks is a located diagnostic.
	dir = writeFiles(t, map[string]string{"net.fbd": "PROGRAM Net\nVAR x : BOOL; y : BOOL; END_VAR\nFBD\n  y := x\nEND_FBD\nEND_PROGRAM\n"})
	if out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) }); code != 0 {
		t.Fatalf("FBD in the subset: exit %d\n%s", code, out)
	}
	dir = writeFiles(t, map[string]string{"lim.fbd": "PROGRAM Lim\nVAR x : REAL; y : REAL; END_VAR\nFBD\n  y := LIMIT(0.0, x, 10.0)\nEND_FBD\nEND_PROGRAM\n"})
	out, code = capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) })
	if code != 1 || !strings.Contains(out, "lim.fbd:4:") || !strings.Contains(out, "no LIMIT block") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if _, code := capture(t, func() int { return runCheck([]string{"--target", "siemens", dir}) }); code != 2 {
		t.Errorf("unknown target: exit %d, want 2", code)
	}
}

func TestLogixWrite(t *testing.T) {
	dir := writeFiles(t, map[string]string{"main.ld": cleanLadder, "pulse.ld": pulseLadder})
	out := filepath.Join(dir, "main.L5X")
	_, code := capture(t, func() int {
		return runLogix([]string{"write", "-o", out, "--controller", "Skid", "--period", "50", filepath.Join(dir, "main.ld")})
	})
	if code != 0 {
		t.Fatalf("write: exit %d", code)
	}
	f, err := l5x.ParseFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if f.Controller.Name != "Skid" || f.Controller.Programs[0].Name != "Main" {
		t.Errorf("controller %s program %s", f.Controller.Name, f.Controller.Programs[0].Name)
	}
	if got := f.Controller.Programs[0].Routines[0].Rungs[0].Text; got != "[XIC(Start) ,XIC(Run) ]XIO(Stop)OTE(Run);" {
		t.Errorf("rung 0 = %s", got)
	}

	bad := filepath.Join(dir, "pulse.L5X")
	printed, code := captureStderr(t, func() int { return runLogix([]string{"write", "-o", bad, filepath.Join(dir, "pulse.ld")}) })
	if code != 1 || !strings.Contains(printed, "[logix/fb]") {
		t.Fatalf("pulse: exit %d\n%s", code, printed)
	}
	if _, err := os.Stat(bad); err == nil {
		t.Error("a refused program still produced a file")
	}
}

// `naut logix write` runs the check `naut check --target logix` runs
// (#1821): an error refuses, by line, and writes no file; a clean program
// writes as before; a warning prints and does not block.
func TestLogixWriteRunsCheck(t *testing.T) {
	bad := "PROGRAM Main\nVAR\n    Out : BOOL;\nEND_VAR\n    Out := Missing;\nEND_PROGRAM\n"
	dir := writeFiles(t, map[string]string{"main.st": bad})
	out := filepath.Join(dir, "out.L5X")
	msg, code := captureStderr(t, func() int { return runLogixWrite([]string{"-o", out, filepath.Join(dir, "main.st")}) })
	if code == 0 || !strings.Contains(msg, "main.st:5") || !strings.Contains(msg, "nothing written") {
		t.Errorf("exit %d:\n%s", code, msg)
	}
	if _, err := os.Stat(out); err == nil {
		t.Errorf("an L5X was written for a program check refuses")
	}

	dir = writeFiles(t, map[string]string{"main.ld": cleanLadder})
	out = filepath.Join(dir, "out.L5X")
	if msg, code := captureStderr(t, func() int { return runLogixWrite([]string{"-o", out, filepath.Join(dir, "main.ld")}) }); code != 0 {
		t.Fatalf("clean program: exit %d\n%s", code, msg)
	}
	if _, err := os.Stat(out); err != nil {
		t.Errorf("clean program wrote nothing: %v", err)
	}
}

// With the L5X going to stdout, check's output never reaches it.
func TestLogixWriteCheckOutputStaysOffStdout(t *testing.T) {
	dir := writeFiles(t, map[string]string{"main.ld": cleanLadder})
	var errOut string
	out, code := capture(t, func() int {
		var c int
		errOut, c = captureStderr(t, func() int { return runLogixWrite([]string{filepath.Join(dir, "main.ld")}) })
		return c
	})
	if code != 0 || !strings.HasPrefix(out, "<?xml") || strings.Contains(out, "naut check") {
		t.Errorf("exit %d, stdout:\n%.300s", code, out)
	}
	if !strings.Contains(errOut, "naut check:") {
		t.Errorf("check's summary went missing:\n%s", errOut)
	}
}

// A warning-only program is written, and the warning is printed.
func TestLogixWriteWarningDoesNotBlock(t *testing.T) {
	src := "PROGRAM Main\nVAR\n    Start : BOOL;\n    Run : BOOL;\nEND_VAR\nLD\n  RUNG r [ Start | Run ] ( Run )\nEND_LD\nEND_PROGRAM\n"
	dir := writeFiles(t, map[string]string{"main.ld": src})
	out := filepath.Join(dir, "out.L5X")
	msg, code := captureStderr(t, func() int { return runLogixWrite([]string{"-o", out, filepath.Join(dir, "main.ld")}) })
	if code != 0 || !strings.Contains(msg, "warning") || !strings.Contains(msg, "[LD005]") {
		t.Errorf("exit %d:\n%s", code, msg)
	}
	if _, err := os.Stat(out); err != nil {
		t.Errorf("a warning-only program was not written: %v", err)
	}
}

// A coil mid-rung or in a branch leg is nautilus ladder (it passes its
// power on), so a plain `naut check` passes it; the Logix target does not
// write one yet, and `--target logix` says so on its line, by rule.
func TestCheckMidRungCoil(t *testing.T) {
	const src = `PROGRAM Main
VAR
    Start : BOOL;
    Stop  : BOOL;
    Run   : BOOL;
    Alm   : BOOL;
END_VAR
LD
  RUNG out (* run, then alarm while stopped *)
    Start ( Run ) [ Stop ( Alm ) | RUNLEG ]
END_LD
END_PROGRAM
`
	// A coil mid-rung and in a leg is written for Logix as it sits.
	dir := writeFiles(t, map[string]string{"main.ld": strings.Replace(src, "RUNLEG", "Run ( Alm )", 1)})
	if out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) }); code != 0 {
		t.Fatalf("--target logix: exit %d, want 0\n%s", code, out)
	}
	// A leg at the right rail that ends in a contact drives nothing: the
	// nautilus runtime runs it, Logix builds no such rung.
	dir = writeFiles(t, map[string]string{"main.ld": strings.Replace(src, "RUNLEG", "Run", 1)})
	out, code := capture(t, func() int { return runCheck([]string{dir}) })
	if code != 0 {
		t.Fatalf("no target: exit %d\n%s", code, out)
	}
	out, code = capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) })
	if code != 1 || !strings.Contains(out, "main.ld:9:1: logix target: a branch leg at the rung's right end ends in Run, which drives nothing") || !strings.Contains(out, "[logix/rail]") {
		t.Fatalf("--target logix: exit %d, want 1 and the leg named on its rung\n%s", code, out)
	}
}
