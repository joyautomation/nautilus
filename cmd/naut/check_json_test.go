package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkJSONIn(t *testing.T, files map[string]string) (checkReport, int, string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{"--json", "-render=false", dir}); return code })
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, out)
	}
	return r, code, dir
}

// #1705 part 4: --json is one object on stdout, with the same findings and
// the same exit code as the text form.
func TestCheckJSONOneObject(t *testing.T) {
	r, code, _ := checkJSONIn(t, map[string]string{
		"washer.sfc": "",
		"main.st":    "PROGRAM main\nVAR x : BOOL; END_VAR\nx := y;\nEND_PROGRAM\n",
	})
	if code != 1 || r.Schema != 1 || r.Files != 2 {
		t.Fatalf("code=%d schema=%d files=%d", code, r.Schema, r.Files)
	}
	if r.Errors < 1 || r.Warnings != 1 || r.Errors+r.Warnings+r.Infos != len(r.Diagnostics) {
		t.Fatalf("counts %+v", r)
	}
	var sawErr, sawWarn bool
	for _, d := range r.Diagnostics {
		if strings.Contains(d.File, `\`) {
			t.Errorf("file not forward-slash: %q", d.File)
		}
		switch {
		case d.Severity == "error" && strings.HasSuffix(d.File, "main.st") && d.Line == 3 && d.Col > 0 && strings.Contains(d.Message, `"y"`):
			sawErr = true
		case d.Severity == "warning" && strings.HasSuffix(d.File, "washer.sfc") && d.Line == 1 && d.Col == 1:
			sawWarn = true
		}
	}
	if !sawErr || !sawWarn {
		t.Errorf("missing the error (%v) or the warning (%v): %+v", sawErr, sawWarn, r.Diagnostics)
	}
}

func TestCheckJSONCleanProjectHasEmptyList(t *testing.T) {
	r, code, _ := checkJSONIn(t, map[string]string{"main.st": "PROGRAM main\nVAR x : BOOL; END_VAR\nx := TRUE;\nEND_PROGRAM\n"})
	if code != 0 || r.Errors != 0 || r.Diagnostics == nil || len(r.Diagnostics) != 0 {
		t.Fatalf("code=%d %+v", code, r)
	}
}

func TestParseCheckLine(t *testing.T) {
	for _, c := range []struct {
		in   string
		want checkDiag
	}{
		{"a/b.st:3:5: undeclared identifier \"y\"", checkDiag{"a/b.st", 3, 5, "error", "", "undeclared identifier \"y\"", ""}},
		{"main.st:1:1: warning: empty [x/y-z]", checkDiag{"main.st", 1, 1, "warning", "x/y-z", "empty", ""}},
		{"nautilus.yaml: logix target: warning: no output [logix/fb-no-output]", checkDiag{"nautilus.yaml", 0, 0, "warning", "logix/fb-no-output", "no output", ""}},
		{"nautilus.yaml: info: note", checkDiag{"nautilus.yaml", 0, 0, "info", "", "note", ""}},
	} {
		if got := parseCheckLine(c.in); got != c.want {
			t.Errorf("%q:\n got %+v\nwant %+v", c.in, got, c.want)
		}
	}
}
