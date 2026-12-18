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
  (* @logix hidden: true *)
  Pad : DINT;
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
VAR_IN_OUT
  (* @logix external-access: "Read Only", required: false *)
  Lim : Limits;
END_VAR
VAR
  (* @logix external-access: "Read/Write", radix: Hex *)
  Held : DINT;
  (* @logix radix: Hex *)
  Arr : ARRAY[0..1] OF DINT;
END_VAR
Open := Cmd;
Held := Gain;
Arr[0] := Held;
END_FUNCTION_BLOCK
`

const pragmaTestProg = `PROGRAM Main
VAR_EXTERNAL Run : BOOL; L : Limits; END_VAR
VAR v : Valve; END_VAR
LD
  RUNG r0
    Run ( v.Cmd )
  RUNG r1
    v:Valve(Cmd := v.Cmd, Gain := 3, Lim := L)
END_LD
END_PROGRAM
`

// Attributes authored as @logix pragmas reach the written L5X, come back
// through an import as the same pragmas, and `naut logix diff` finds the
// import SAME as the upload: losing any one of them reads CHANGED.
// pragmaProject writes the fixture project and its L5X, returning both.
func pragmaProject(t *testing.T) (dir, up string) {
	t.Helper()
	dir = t.TempDir()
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
	up = filepath.Join(t.TempDir(), "up.L5X")
	var c int
	e, _ := captureStderr(t, func() int {
		captureStdout(t, func() int {
			c = runLogixWrite([]string{filepath.Join(dir, "Main.ld"), "-o", up, "--controller", "Mini"})
			return c
		})
		return c
	})
	if c != 0 {
		t.Fatalf("write: %d %s", c, e)
	}
	return dir, up
}

// importOf imports the upload into a fresh project directory.
func importOf(t *testing.T, up string) string {
	t.Helper()
	proj := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	return proj
}

func TestLogixPragmaRoundTrip(t *testing.T) {
	_, up := pragmaProject(t)
	raw, _ := os.ReadFile(up)
	for _, want := range []string{`Radix="Hex" Hidden="false"`, `Vendor="Acme"`, `Class="Safety"`, `Required="false" Visible="false"`, `ExternalAccess="Read Only"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("the upload lacks %s", want)
		}
	}
	proj := importOf(t, up)
	src, _ := os.ReadFile(filepath.Join(proj, "lib", "logix_types.st"))
	for _, want := range []string{`@logix external-access: "Read Only", radix: Exponential`, `@logix radix: Hex`, `@logix hidden: true`} {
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
	stdout, _, code := diffRun(t, proj, up)
	if code != 0 {
		t.Errorf("the import differs from its upload (exit %d):\n%s", code, stdout)
	}
	for _, l := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(l, "CHANGED") || strings.HasPrefix(l, "REFUSED") || strings.HasPrefix(l, "EQUIVALENT-TEXT") || strings.HasPrefix(l, "NOT-CARRIED") {
			t.Errorf("the import differs from its upload: %s", l)
		}
	}
}

// An attribute the project lost is CHANGED, one key at a time: the import
// is SAME, then each pragma key is cut out of the project and the diff must
// say so. (Fable review of #1864: member radix read EQUIVALENT-TEXT.)
func TestLogixPragmaLostKeyIsChanged(t *testing.T) {
	_, up := pragmaProject(t)
	proj := importOf(t, up)
	if out, _, code := diffRun(t, proj, up); code != 0 {
		t.Fatalf("the import itself differs (exit %d):\n%s", code, out)
	}
	read := func(sub string) (string, string) {
		var path string
		filepath.WalkDir(filepath.Join(proj, "lib"), func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.Contains(strings.ToLower(filepath.Base(p)), sub) {
				path = p
			}
			return nil
		})
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return path, string(b)
	}
	cuts := []struct{ file, from, to string }{
		{"types", `external-access: "Read Only", radix: Exponential`, `external-access: "Read Only"`},
		{"types", `external-access: "Read Only", radix: Exponential`, `radix: Exponential`},
		{"types", `@logix radix: Hex`, `@logix hidden: false`}, // member radix
		{"types", `@logix hidden: true`, `@logix radix: Decimal`},
		{"valve", `revision: 2.1`, `revision: 3.0`},
		{"valve", `vendor: Acme`, `vendor: Other`},
		{"valve", `class: Safety`, `class: Standard`},
		{"valve", `required: false, visible: false`, `visible: false`},
		{"valve", `required: false, visible: false`, `required: false`},
		{"valve", `@logix external-access: "Read Only", radix: Octal`, `@logix radix: Octal`}, // param
		{"valve", `@logix external-access: "Read Only", radix: Octal`, `@logix external-access: "Read Only"`},
		{"valve", `@logix external-access: None`, `@logix radix: Decimal`},
		{"valve", `external-access: "Read Only", required: false`, `required: false`}, // InOut
		{"valve", `external-access: "Read/Write", radix: Hex`, `external-access: "Read/Write"`},
		{"valve", `external-access: "Read/Write", radix: Hex`, `radix: Hex`},
		{"valve", "(* @logix radix: Hex *)\n    Arr", "(* @logix radix: Decimal *)\n    Arr"}, // array local
	}
	for _, c := range cuts {
		path, src := read(c.file)
		if !strings.Contains(src, c.from) {
			t.Errorf("fixture: %s lacks %q:\n%s", c.file, c.from, src)
			continue
		}
		os.WriteFile(path, []byte(strings.Replace(src, c.from, c.to, 1)), 0o644)
		out, _, code := diffRun(t, proj, up)
		if code != 1 || !strings.Contains(out, "CHANGED") {
			t.Errorf("%s: %q -> %q: exit %d, want 1 with a CHANGED item:\n%s", c.file, c.from, c.to, code, out)
		}
		os.WriteFile(path, []byte(src), 0o644)
	}
}

// An Add-On Instruction exported without a Vendor attribute comes back
// without one, with no pragma at all: the writer writes a Vendor only when
// a `vendor:` pragma gives one.
func TestLogixPragmaNoVendorRoundTrips(t *testing.T) {
	_, up := pragmaProject(t)
	raw, _ := os.ReadFile(up)
	stripped := strings.Replace(string(raw), ` Vendor="Acme"`, "", 1)
	if stripped == string(raw) {
		t.Fatal("the fixture's upload has no Vendor to strip")
	}
	os.WriteFile(up, []byte(stripped), 0o644)
	proj := importOf(t, up)
	var blk string
	filepath.WalkDir(filepath.Join(proj, "lib"), func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.Contains(strings.ToLower(filepath.Base(p)), "valve") {
			b, _ := os.ReadFile(p)
			blk = string(b)
		}
		return nil
	})
	if strings.Contains(blk, "vendor") {
		t.Errorf("an upload without a Vendor imports with a vendor pragma:\n%s", blk)
	}
	if out, _, code := diffRun(t, proj, up); code != 0 {
		t.Errorf("an upload without a Vendor reads different from its import (exit %d):\n%s", code, out)
	}
}
