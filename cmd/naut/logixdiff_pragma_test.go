package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pragmaTestLib = `TYPE Limits : STRUCT
  (* @logix external-access: "Read Only", radix: Exponential *)
  Hi : REAL;
  (* @logix radix: Hex *)
  Mask : DINT;
  Plain : DINT;
END_STRUCT
END_TYPE

(* @logix revision: "2.1", vendor: Acme, class: Safety *)
FUNCTION_BLOCK Valve
VAR_INPUT
  (* @logix required: false, visible: false *)
  Cmd : BOOL;
  (* @logix radix: Octal, external-access: "Read Only" *)
  Gain : DINT;
END_VAR
VAR_OUTPUT
  (* @logix external-access: None *)
  Open : BOOL;
END_VAR
VAR
  (* @logix external-access: "Read/Write", radix: Hex *)
  Held : DINT;
END_VAR
Open := Cmd;
Held := Gain;
END_FUNCTION_BLOCK
`

const pragmaTestProg = `PROGRAM Main
VAR_EXTERNAL Run : BOOL; L : Limits; END_VAR
VAR v : Valve; END_VAR
LD
  RUNG r
    Run v:Valve(Gain := 3)
END_LD
END_PROGRAM
`

// Attributes authored as @logix pragmas reach the written L5X, come back
// through an import as the same pragmas, and `naut logix diff` finds the
// import SAME as the upload: losing any one of them reads CHANGED.
func TestLogixPragmaRoundTrip(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "lib"), 0o755)
	for name, body := range map[string]string{
		"nautilus.yaml": "name: p\ntasks:\n  - program: Main.ld\n    scan: 100ms\ntags:\n  - { name: Run, role: input, init: false }\n  - { name: L, role: state, type: Limits }\ntarget:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n",
		"Main.ld":       pragmaTestProg,
		"lib/valve.st":  pragmaTestLib,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	if _, errOut, code := func() (string, string, int) {
		var c int
		e, _ := captureStderr(t, func() int {
			captureStdout(t, func() int {
				c = runLogixWrite([]string{filepath.Join(dir, "Main.ld"), "-o", up, "--controller", "Mini"})
				return c
			})
			return c
		})
		return "", e, c
	}(); code != 0 {
		t.Fatalf("write: %d %s", code, errOut)
	}
	raw, _ := os.ReadFile(up)
	for _, want := range []string{`Radix="Hex" Hidden="false"`, `Vendor="Acme"`, `Class="Safety"`, `Required="false" Visible="false"`, `ExternalAccess="Read Only"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("the upload lacks %s", want)
		}
	}
	proj := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	src, _ := os.ReadFile(filepath.Join(proj, "lib", "logix_types.st"))
	for _, want := range []string{`@logix external-access: "Read Only", radix: Exponential`, `@logix radix: Hex`} {
		if !strings.Contains(string(src), want) {
			t.Errorf("the imported types lack %s:\n%s", want, src)
		}
	}
	var blk string
	filepath.WalkDir(filepath.Join(proj, "lib"), func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.Contains(strings.ToLower(filepath.Base(p)), "valve") {
			b, _ := os.ReadFile(p)
			blk = string(b)
		}
		return nil
	})
	for _, want := range []string{`@logix revision: 2.1, vendor: Acme, class: Safety`, `@logix required: false, visible: false`, `@logix external-access: "Read Only", radix: Octal`, `@logix external-access: None`} {
		if !strings.Contains(blk, want) {
			t.Errorf("the imported block lacks %s:\n%s", want, blk)
		}
	}
	stdout, _, _ := diffRun(t, proj, up)
	for _, l := range strings.Split(stdout, "\n") {
		if (strings.HasPrefix(l, "CHANGED") || strings.HasPrefix(l, "REFUSED")) &&
			(strings.Contains(l, "udt") || strings.Contains(l, "aoi")) {
			t.Errorf("the import differs from its upload: %s\n%s", l, stdout)
		}
	}
}
