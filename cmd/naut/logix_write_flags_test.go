package main

import (
	"os"
	"path/filepath"
	"testing"
)

// naut logix write takes its flags after the file too (#1568: flags after
// <program.ld> were refused with the usage line, as Go's flag package stops
// at the first argument that is not a flag).
func TestLogixWriteFlagsAfterTheFile(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "main.ld")
	src := "PROGRAM Main\nVAR_EXTERNAL\n  a : BOOL;\n  x : BOOL;\nEND_VAR\nLD\n  RUNG r0 (* a drives x *)\n    a ( x )\nEND_LD\nEND_PROGRAM\n"
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-o", filepath.Join(dir, "before.L5X"), prog},
		{prog, "-o", filepath.Join(dir, "after.L5X"), "-routine", "R1"},
	} {
		msg, code := captureStderr(t, func() int { return runLogixWrite(args) })
		if code != 0 {
			t.Errorf("naut logix write %v: exit %d\n%s", args, code, msg)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "after.L5X")); err != nil {
		t.Errorf("flags after the file: no L5X written (%v)", err)
	}
	if _, code := captureStderr(t, func() int { return runLogixWrite([]string{prog, "extra.ld"}) }); code != 2 {
		t.Errorf("two files: exit %d, want 2 (one program per write)", code)
	}
}
