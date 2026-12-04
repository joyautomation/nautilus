package main

import (
	"encoding/json"
	"github.com/joyautomation/nautilus/logix/writer"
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

// The contract between the text and the JSON form, over every example
// project and a broken one: the whole of stdout in --json is one object;
// it reports errors exactly when the exit code is 1; and its warnings are
// the text's.
func TestCheckJSONMatchesText(t *testing.T) {
	dirs, _ := filepath.Glob("../../examples/*")
	broken := t.TempDir()
	os.WriteFile(filepath.Join(broken, "main.st"), []byte("PROGRAM main\nVAR x : BOOL; END_VAR\nx := y;\nEND_PROGRAM\n"), 0o644)
	os.WriteFile(filepath.Join(broken, "washer.sfc"), nil, 0o644)
	dirs = append(dirs, broken)
	for _, dir := range dirs {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		t.Run(filepath.Base(dir), func(t *testing.T) {
			var tcode, jcode int
			text := captureStdout(t, func() int { tcode = runCheck([]string{"-render=false", dir}); return tcode })
			js := captureStdout(t, func() int { jcode = runCheck([]string{"--json", "-render=false", dir}); return jcode })
			if tcode != jcode {
				t.Errorf("exit code text %d, json %d", tcode, jcode)
			}
			if tcode == 2 {
				if js != "" {
					t.Errorf("a usage error prints no JSON, got %q", js)
				}
				return // e.g. a project with no program files: said on stderr
			}
			var r checkReport
			if err := json.Unmarshal([]byte(js), &r); err != nil {
				t.Fatalf("stdout is not one JSON object: %v\n%s", err, js)
			}
			if (r.Errors > 0) != (tcode == 1) {
				t.Errorf("errors=%d but exit code %d", r.Errors, tcode)
			}
			if n := strings.Count(text, ": warning: "); n != r.Warnings {
				t.Errorf("text has %d warning lines, json %d", n, r.Warnings)
			}
			for _, d := range r.Diagnostics {
				if d.ID == "" || d.Severity == "" {
					t.Errorf("a diagnostic with no ID or severity: %+v", d)
				}
			}
		})
	}
}

// A build tool's message that starts with its own position is reported at
// that position (the one message read for one), as a warning.
func TestCheckJSONHMIWarningPosition(t *testing.T) {
	d := hmiDiag("nautilus.yaml", "hmi/warning", sevWarning, "hmi/src/routes/app.css:3:13: Unexpected token")
	chk = &checkSink{json: true}
	emit(d)
	got := chk.diags[0]
	if got.Severity != "warning" || got.File != "hmi/src/routes/app.css" || got.Line != 3 || got.Col != 13 {
		t.Errorf("got %+v", got)
	}
	if want := "nautilus.yaml: warning: hmi: hmi/src/routes/app.css:3:13: Unexpected token"; d.Text() != want {
		t.Errorf("text %q, want %q", d.Text(), want)
	}
}

// An error's ID is for machines: @allow does not silence it.
func TestAllowDoesNotSilenceAnErrorID(t *testing.T) {
	out, code := checkIn(t, map[string]string{
		"main.st": "(* @allow st/compile: trust me *)\nPROGRAM main\nVAR x : BOOL; END_VAR\nx := y;\nEND_PROGRAM\n",
	})
	if code != 1 || !strings.Contains(out, `"y"`) {
		t.Fatalf("exit %d, the error must stay:\n%s", code, out)
	}
	for _, c := range checkIDs {
		if warn, _ := writer.IsWarningRule(c.ID); warn {
			t.Errorf("%s is a Logix warning rule: an ID of check's own must not be one", c.ID)
		}
	}
}
