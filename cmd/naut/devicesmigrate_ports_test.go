package main

import (
	"bytes"
	"github.com/joyautomation/nautilus/internal/project"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// portsMigrateProject is a git-tracked tags-mode ports project (portsProjectIn)
// whose program, suite and HMI file also name the port's identity tags and
// Rearm.
func portsMigrateProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	portsProjectIn(t, dir, "10.0.0.21", false)
	if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
		t.Fatal("devices add")
	}
	for name, body := range map[string]string{
		"extra.st":       "PROGRAM Extra\nIF LEVEL1__IdentityFault AND LEVEL1__Identity = 2 THEN LEVEL1__Rearm := TRUE; END_IF;\n(* LEVEL1_Teach in a comment *)\nEND_PROGRAM\n",
		"main_test.yaml": "tests:\n  - name: teach\n    steps:\n      - given: { LEVEL1_Teach: true, LEVEL1__Rearm: true }\n        expect: { LEVEL1__IdentityFault: false }\n",
		"screen.json":    `{"controls": [{"bind": "LEVEL1_Mode"}, {"bind": "LEVEL1__Identity"}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	y, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	y = []byte(strings.Replace(string(y), "scan: 20ms }]", "scan: 20ms }, { program: extra.st, scan: 20ms }]", 1))
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), y, 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "init")
	return dir
}

// naut devices migrate renames a port's command, Rearm and identity names by
// token, as a dry run first, and a second run changes nothing; the result
// passes naut check.
func TestMigrateRenamesAPortsNames(t *testing.T) {
	dir := portsMigrateProject(t)
	before := readAll(t, dir)

	out, code := migrate(t, "-dry-run", dir)
	if code != 0 || !strings.Contains(out, "(dry run: nothing was written)") {
		t.Fatalf("dry run exit %d:\n%s", code, out)
	}
	for _, want := range []string{
		"LEVEL1_Teach -> LEVEL1.Cmd.Teach",
		"LEVEL1__Rearm -> LEVEL1.Cmd.Rearm",
		"LEVEL1__Identity -> LEVEL1.Identity",
		"LEVEL1__IdentityFault -> LEVEL1.IdentityFault",
		"identity-fault alarm's id changes",
		"Rearm is an event now",
		"per-member keys",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	if got := readAll(t, dir); !sameTree(got, before) {
		t.Fatal("a dry run wrote files")
	}

	if out, code := migrate(t, dir); code != 0 {
		t.Fatalf("migrate exit %d:\n%s", code, out)
	}
	got := readAll(t, dir)
	extra := got["extra.st"]
	for _, want := range []string{"LEVEL1.IdentityFault AND LEVEL1.Identity = 2", "LEVEL1.Cmd.Rearm := TRUE", "(* LEVEL1_Teach in a comment *)"} {
		if !strings.Contains(extra, want) {
			t.Errorf("extra.st lacks %q:\n%s", want, extra)
		}
	}
	if !strings.Contains(got["main.st"], "LEVEL1.Cmd.Teach := Teach;") || !strings.Contains(got["main.st"], "Seen := LEVEL1.Level;") {
		t.Errorf("main.st:\n%s", got["main.st"])
	}
	if !strings.Contains(got["main_test.yaml"], "LEVEL1.Cmd.Teach: true, LEVEL1.Cmd.Rearm: true") || !strings.Contains(got["main_test.yaml"], "LEVEL1.IdentityFault: false") {
		t.Errorf("suite:\n%s", got["main_test.yaml"])
	}
	if !strings.Contains(got["screen.json"], `"LEVEL1.Cmd.Mode"`) || !strings.Contains(got["screen.json"], `"LEVEL1.Identity"`) {
		t.Errorf("screen:\n%s", got["screen.json"])
	}
	if !strings.Contains(got["nautilus.yaml"], "device-commands: members") {
		t.Errorf("manifest lacks device-commands: members:\n%s", got["nautilus.yaml"])
	}

	// The result is a project naut check accepts.
	var chk int
	co := captureStdout(t, func() int { chk = runCheck([]string{dir}); return chk })
	if chk != 0 || !strings.Contains(co, "0 with errors") {
		t.Errorf("naut check after migrate exited %d:\n%s", chk, co)
	}

	// Second run: nothing changes.
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "migrated")
	again := readAll(t, dir)
	if out, code := migrate(t, dir); code != 0 || !strings.Contains(out, "nothing to migrate") {
		t.Fatalf("second run exit %d:\n%s", code, out)
	}
	if !sameTree(readAll(t, dir), again) {
		t.Error("a second run changed files")
	}
}

// naut check on a tags-mode ports project suggests the migration now.
func TestCheckSuggestsMigratingAPortsProject(t *testing.T) {
	dir := t.TempDir()
	portsProjectIn(t, dir, "10.0.0.21", false)
	if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
		t.Fatal("devices add")
	}
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{dir}); return code })
	if !strings.Contains(out, "run `naut devices migrate` to use") {
		t.Errorf("check does not suggest the migration (exit %d):\n%s", code, out)
	}
}

// The report's port lines name the Sparkplug placement only for a project that
// publishes Sparkplug.
func TestMigrateReportNamesPortChanges(t *testing.T) {
	var b bytes.Buffer
	printMigrateReport(&b, &project.Manifest{}, nil, []string{"LEVEL1"}, nil)
	if s := b.String(); !strings.Contains(s, "IO-Link ports (LEVEL1)") || strings.Contains(s, "published at the node level") {
		t.Errorf("report:\n%s", s)
	}
	b.Reset()
	printMigrateReport(&b, &project.Manifest{Sparkplug: &project.SparkplugConfig{}}, nil, []string{"LEVEL1"}, nil)
	if !strings.Contains(b.String(), "published at the node level") {
		t.Errorf("report:\n%s", b.String())
	}
}
