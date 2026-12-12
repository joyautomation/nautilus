package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const progTagProg = `PROGRAM Main
VAR_EXTERNAL Run : BOOL; Cap : DINT; END_VAR
VAR
  Out : BOOL;
  Mask : DINT := 255; (* @logix radix: Hex, external-access: "Read Only" *)
  Hid : BOOL; (* @logix external-access: None *)
  Limit : DINT := 7; (* @logix constant: true *)
  Gain : REAL := 1.5; (* @logix radix: Exponential *)
END_VAR
LD
  RUNG r1
    Run Hid GT(Mask, Limit) GT(Gain, 0.5) GT(Cap, 1) ( Out )
END_LD
END_PROGRAM
`

func progTagProject(t *testing.T) (dir, up string) {
	t.Helper()
	dir = t.TempDir()
	for name, body := range map[string]string{
		"nautilus.yaml": "name: p\ntasks:\n  - program: Main.ld\n    scan: 100ms\ntags:\n  - { name: Run, role: input, init: false }\n  - { name: Cap, role: input, init: 5, logix: { constant: true } }\ntarget:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n",
		"Main.ld":       progTagProg,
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

// Program-scope tag attributes (ExternalAccess, Radix, Constant) and a
// controller tag's Constant come across the import and are written back
// as they were: the import is SAME as its upload.
func TestLogixProgramTagAttrsRoundTrip(t *testing.T) {
	_, up := progTagProject(t)
	raw, _ := os.ReadFile(up)
	for _, want := range []string{
		`<Tag Name="Mask" TagType="Base" DataType="DINT" Radix="Hex" Constant="false" ExternalAccess="Read Only">`,
		`<DataValue DataType="DINT" Radix="Hex" Value="16#0000_00ff"/>`,
		`<Tag Name="Hid" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="None">`,
		`<Tag Name="Limit" TagType="Base" DataType="DINT" Radix="Decimal" Constant="true" ExternalAccess="Read/Write">`,
		`<Tag Name="Gain" TagType="Base" DataType="REAL" Radix="Exponential" Constant="false" ExternalAccess="Read/Write">`,
		`<Tag Name="Cap" TagType="Base" DataType="DINT" Radix="Decimal" Constant="true" ExternalAccess="Read/Write">`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("the upload lacks %s:\n%s", want, raw)
		}
	}
	proj := importOf(t, up)
	prog := readProgTagFile(t, proj)
	for _, want := range []string{`@logix external-access: "Read Only", radix: Hex`, `@logix external-access: None`, `@logix constant: true`, `@logix radix: Exponential`} {
		if !strings.Contains(prog, want) {
			t.Errorf("the imported program lacks %s:\n%s", want, prog)
		}
	}
	tags, _ := os.ReadFile(filepath.Join(proj, "tags", "logix.yaml"))
	if !strings.Contains(string(tags), "constant: true") {
		t.Errorf("the tag file lacks the controller Constant:\n%s", tags)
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

func readProgTagFile(t *testing.T, proj string) string {
	t.Helper()
	var out string
	filepath.WalkDir(proj, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (strings.HasSuffix(p, ".ld") || strings.HasSuffix(p, ".st")) {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "Mask") && strings.Contains(string(b), "PROGRAM") {
				out = p
			}
		}
		return nil
	})
	if out == "" {
		t.Fatal("no imported program declares Mask")
	}
	b, _ := os.ReadFile(out)
	return string(b)
}

// Each key a program tag lost is CHANGED, one at a time.
func TestLogixProgramTagLostKeyIsChanged(t *testing.T) {
	_, up := progTagProject(t)
	proj := importOf(t, up)
	if out, _, code := diffRun(t, proj, up); code != 0 {
		t.Fatalf("the import itself differs (exit %d):\n%s", code, out)
	}
	progPath := func() string {
		var p string
		filepath.WalkDir(proj, func(q string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(q, ".ld") {
				if b, _ := os.ReadFile(q); strings.Contains(string(b), "Mask") {
					p = q
				}
			}
			return nil
		})
		return p
	}()
	tagsPath := filepath.Join(proj, "tags", "logix.yaml")
	cuts := []struct{ file, from, to string }{
		{progPath, `external-access: "Read Only", radix: Hex`, `radix: Hex`},
		{progPath, `external-access: "Read Only", radix: Hex`, `external-access: "Read Only"`},
		{progPath, `@logix external-access: None`, `@logix radix: Decimal`},
		{progPath, `@logix constant: true`, `@logix radix: Decimal`},
		{progPath, `@logix radix: Exponential`, `@logix radix: Float`},
		{tagsPath, `constant: true`, `radix: Decimal`},
	}
	for _, c := range cuts {
		b, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		if !strings.Contains(src, c.from) {
			t.Errorf("fixture: %s lacks %q:\n%s", c.file, c.from, src)
			continue
		}
		os.WriteFile(c.file, []byte(strings.Replace(src, c.from, c.to, 1)), 0o644)
		out, _, code := diffRun(t, proj, up)
		if code != 1 || !strings.Contains(out, "CHANGED") {
			t.Errorf("%q -> %q: exit %d, want 1 with a CHANGED item:\n%s", c.from, c.to, code, out)
		}
		os.WriteFile(c.file, b, 0o644)
	}
}

// A BOOL carrying a radix (a UDT member, a program tag) comes back as the
// same pragma and the import reads SAME as its upload; the data stays 0/1
// (the Studio spelling of a BOOL's value in Binary is NOT MEASURED).
func TestLogixBoolRadixRoundTrips(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "lib"), 0o755)
	for name, body := range map[string]string{
		"nautilus.yaml": "name: p\ntasks:\n  - program: Main.ld\n    scan: 100ms\ntags:\n  - { name: Run, role: input, init: false }\n  - { name: F, role: state, type: Flags }\ntarget:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n",
		"Main.ld":       "PROGRAM Main\nVAR_EXTERNAL Run : BOOL; F : Flags; END_VAR\nVAR\n  Out : BOOL;\n  Bit : BOOL; (* @logix radix: Binary *)\nEND_VAR\nLD\n  RUNG r1\n    Run Bit F.On ( Out )\nEND_LD\nEND_PROGRAM\n",
		"lib/flags.st":  "TYPE Flags : STRUCT\n  (* @logix radix: Binary *)\n  On : BOOL;\n  Off : BOOL;\nEND_STRUCT\nEND_TYPE\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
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
	raw, _ := os.ReadFile(up)
	if !strings.Contains(string(raw), `Name="On" DataType="BOOL" Dimension="0" Radix="Binary"`) || !strings.Contains(string(raw), `<Tag Name="Bit" TagType="Base" DataType="BOOL" Radix="Binary"`) {
		t.Fatalf("the BOOL radix is not written:\n%s", raw)
	}
	proj := importOf(t, up)
	out, _, code := diffRun(t, proj, up)
	if code != 0 {
		t.Errorf("the import differs from its upload (exit %d):\n%s", code, out)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "CHANGED") || strings.HasPrefix(l, "REFUSED") {
			t.Errorf("the import differs from its upload: %s", l)
		}
	}
}
