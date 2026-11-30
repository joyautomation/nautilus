package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var testRenames = renameIndex([]rename{
	{"PUMP_ControlWord", "PUMP.Cmd.ControlWord"},
	{"PUMP_Reference1", "PUMP.Cmd.Reference1"},
})

// ST, ladder, FBD and SFC are rewritten by token: only an identifier that is
// the command, and not a member of something else, changes. A name inside a
// longer identifier, a comment, a string or a field of another struct stays.
func TestMigrateRewritesSourcesByToken(t *testing.T) {
	src := `PROGRAM Main
(* PUMP_ControlWord is written below; PUMP_ControlWord2 is another tag *)
// PUMP_ControlWord again
msg := 'set PUMP_ControlWord now';
PUMP_ControlWord := 16#047F;
pump_controlword := pump_controlword OR 1;
PUMP_ControlWord2 := 1;
Other.PUMP_ControlWord := 2;
x := PUMP_ControlWord.3 AND PUMP_Reference1;
END_PROGRAM
`
	got, n, manual := rewriteSource(src, testRenames)
	if len(manual) != 0 {
		t.Fatalf("manual: %v", manual)
	}
	want := strings.NewReplacer(
		"\nPUMP_ControlWord := 16#047F;", "\nPUMP.Cmd.ControlWord := 16#047F;",
		"\npump_controlword := pump_controlword OR 1;", "\nPUMP.Cmd.ControlWord := PUMP.Cmd.ControlWord OR 1;",
		"x := PUMP_ControlWord.3 AND PUMP_Reference1;", "x := PUMP.Cmd.ControlWord.3 AND PUMP.Cmd.Reference1;",
	).Replace(src)
	if got != want || n != 5 {
		t.Errorf("n=%d\n got:\n%s\nwant:\n%s", n, got, want)
	}
	// Ladder bodies and their declarations are tokens too.
	ld := "PROGRAM P\nVAR_EXTERNAL\n  Req : BOOL;\nEND_VAR\nLD\n  RUNG r1 (* PUMP_ControlWord *)\n    [ Req | /Req ] ( PUMP_ControlWord )\n"
	if got, n, _ := rewriteSource(ld, testRenames); n != 1 || !strings.Contains(got, "( PUMP.Cmd.ControlWord )") || !strings.Contains(got, "(* PUMP_ControlWord *)") {
		t.Errorf("ladder: n=%d\n%s", n, got)
	}
}

// A declaration of a command's name cannot be rewritten, and is said.
func TestMigrateRefusesADeclaredCommand(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL\n  PUMP_ControlWord : WORD;\nEND_VAR\nPUMP_ControlWord := 1;\nEND_PROGRAM\n"
	_, _, manual := rewriteSource(src, testRenames)
	if len(manual) != 1 || !strings.Contains(manual[0], "line 3") || !strings.Contains(manual[0], "declares PUMP_ControlWord") {
		t.Errorf("manual = %v", manual)
	}
}

// YAML and JSON: the exact names change, as keys and as values, where they
// stand, comments and layout kept; a plant: subtree is the virtual devices'
// and stays; a mention inside text and a glob that covered a command are said.
func TestMigrateRewritesDataExactly(t *testing.T) {
	src := `# PUMP_ControlWord is the command
tests:
  - name: runs
    steps:
      - given: { Start: true }
        expect: { PUMP_ControlWord: 1151, "PUMP_Reference1": 5 }   # PUMP_ControlWord
        plant: { PUMP_ControlWord: 7 }
opcua:
  writable: [ PUMP_ControlWord, 'PUMP_Reference1', PUMP_ControlWord2, "PUMP_*" ]
desc: "writes PUMP_ControlWord when started"
`
	got, n, notes, err := rewriteData(src, testRenames, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.NewReplacer(
		"expect: { PUMP_ControlWord: 1151, \"PUMP_Reference1\": 5 }", "expect: { PUMP.Cmd.ControlWord: 1151, \"PUMP.Cmd.Reference1\": 5 }",
		"[ PUMP_ControlWord, 'PUMP_Reference1', PUMP_ControlWord2,", "[ PUMP.Cmd.ControlWord, 'PUMP.Cmd.Reference1', PUMP_ControlWord2,",
	).Replace(src)
	if got != want || n != 4 {
		t.Errorf("n=%d\n got:\n%s\nwant:\n%s", n, got, want)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "mentions pump_controlword") || !strings.Contains(joined, `the pattern "PUMP_*"`) {
		t.Errorf("notes:\n%s", joined)
	}
	js := `{"panel": {"bind": "PUMP_ControlWord", "label": "PUMP_ControlWord2", "tags": ["PUMP_Reference1"]}}`
	if got, n, _, err := rewriteData(js, testRenames, nil); err != nil || n != 2 || !strings.Contains(got, `"bind": "PUMP.Cmd.ControlWord"`) || !strings.Contains(got, `"PUMP_ControlWord2"`) {
		t.Errorf("json: n=%d err=%v\n%s", n, err, got)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// migrateProject is a git-tracked project with a drive row, a program, a
// suite and an HMI file that use the command tag, and a virtual devices'
// plant that names it too (the virtual device's own, which must not move).
func migrateProject(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := libProject(t, libProgram)
	if err := addProfile(dir, "abb-acs355-fmbt21", "", io.Discard); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"main_test.yaml":       "devices: true\ntests:\n  - name: trips\n    steps:\n      - plant: { CONV_Trip: true }\n        advance: 200ms\n        expect: { CONV_ControlWord: 128 }\n",
		"screen.json":          `{"controls": [{"bind": "CONV_ControlWord"}]}`,
		"plant.st":             "PROGRAM Process\nCONV_Trip := CONV_ControlWord > 5;\nEND_PROGRAM\n",
		"virtual-devices.yaml": "model: { program: plant.st }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A vendored profile's simulator runs in the virtual device, whose command
	// tag names are its own.
	if err := os.WriteFile(filepath.Join(dir, "profiles", "hook.st"), []byte("FUNCTION_BLOCK Hook\nVAR_INPUT\n  CONV_ControlWord : WORD;\nEND_VAR\nEND_FUNCTION_BLOCK\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "init")
	return dir
}

func readAll(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.Contains(p, "/.git/") {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(dir, p)
			out[rel] = string(b)
		}
		return nil
	})
	return out
}

func migrate(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var b bytes.Buffer
	code := runDevicesMigrate(args, &b)
	return b.String(), code
}

func TestMigrateEndToEnd(t *testing.T) {
	dir := migrateProject(t)
	before := readAll(t, dir)

	// A dry run shows the diff and writes nothing.
	out, code := migrate(t, "-dry-run", dir)
	if code != 0 || !strings.Contains(out, "+   CONV.Cmd.ControlWord := 16#0080;") || !strings.Contains(out, "(dry run: nothing was written)") {
		t.Fatalf("dry run exit %d:\n%s", code, out)
	}
	if got := readAll(t, dir); !sameTree(got, before) {
		t.Fatal("a dry run wrote files")
	}

	// A dirty tree is refused, and so is no git at all.
	if err := os.WriteFile(filepath.Join(dir, "main.st"), []byte(libProgram+"(* edit *)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, code := migrate(t, dir); code == 0 {
		t.Fatal("migrate ran on a dirty tree")
	}
	git(t, dir, "checkout", "--", "main.st")
	nogit := t.TempDir()
	if err := os.CopyFS(nogit, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(nogit, ".git"))
	if _, code := migrate(t, nogit); code == 0 {
		t.Fatal("migrate ran outside a git repository")
	}

	// The real run.
	out, code = migrate(t, dir)
	if code != 0 || !strings.Contains(out, "CONV_ControlWord -> CONV.Cmd.ControlWord") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	after := readAll(t, dir)
	if !strings.Contains(after["nautilus.yaml"], "device-commands: members\ndevices:") {
		t.Errorf("nautilus.yaml:\n%s", after["nautilus.yaml"])
	}
	if !strings.Contains(after["main.st"], "CONV.Cmd.ControlWord := 16#0080;") ||
		!strings.Contains(after["main_test.yaml"], "expect: { CONV.Cmd.ControlWord: 128 }") ||
		!strings.Contains(after["screen.json"], `"bind": "CONV.Cmd.ControlWord"`) {
		t.Errorf("a use was not renamed:\n%v", after)
	}
	// The virtual device's own plant, its tags, the test's plant: step and the
	// vendored profile are not the controller's, and are untouched.
	for _, name := range []string{"plant.st", "virtual-devices.yaml", "profiles/abb-acs355-fmbt21.yaml", "profiles/hook.st"} {
		if after[name] != before[name] {
			t.Errorf("%s changed:\n%s", name, after[name])
		}
	}
	if !strings.Contains(after["main_test.yaml"], "plant: { CONV_Trip: true }") {
		t.Errorf("a plant: step changed:\n%s", after["main_test.yaml"])
	}
	if code := runCheck([]string{dir}); code != 0 {
		t.Errorf("the migrated project does not pass naut check (%d)", code)
	}

	// A second run changes nothing.
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "migrated")
	out, code = migrate(t, dir)
	if code != 0 || !strings.Contains(out, "nothing to migrate") {
		t.Fatalf("second run exit %d:\n%s", code, out)
	}
	if got := readAll(t, dir); !sameTree(got, after) {
		t.Fatal("a second run changed files")
	}
}

func sameTree(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A declared command, which cannot be rewritten, stops the whole migration
// before any file is written.
func TestMigrateWritesNothingWhenAFileNeedsAHandEdit(t *testing.T) {
	dir := migrateProject(t)
	if err := os.WriteFile(filepath.Join(dir, "lib.st"), []byte("PROGRAM Lib\nVAR_EXTERNAL\n  CONV_ControlWord : WORD;\nEND_VAR\nEND_PROGRAM\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "lib")
	before := readAll(t, dir)
	if _, code := migrate(t, dir); code == 0 {
		t.Fatal("migrate passed a declared command")
	}
	if got := readAll(t, dir); !sameTree(got, before) {
		t.Fatal("migrate wrote files before refusing")
	}
}

// naut check says once that the rows still make command tags, naming one and
// the member it becomes; a migrated project says nothing of the kind.
func TestCheckSuggestsMigrate(t *testing.T) {
	dir := migrateProject(t)
	out := captureStdout(t, func() int { runCheck([]string{dir}); return 0 })
	if strings.Count(out, "naut devices migrate") != 1 || !strings.Contains(out, "(CONV_ControlWord); run `naut devices migrate` to use CONV.Cmd.ControlWord") {
		t.Errorf("tags mode:\n%s", out)
	}
	if _, code := migrate(t, dir); code != 0 {
		t.Fatal("migrate failed")
	}
	out = captureStdout(t, func() int { runCheck([]string{dir}); return 0 })
	if strings.Contains(out, "naut devices migrate") {
		t.Errorf("members mode still suggests migrate:\n%s", out)
	}
}
