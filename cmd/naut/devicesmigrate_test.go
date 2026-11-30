package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/internal/project"
)

var testRenames = renameIndex([]rename{
	{old: "PUMP_ControlWord", new: "PUMP.Cmd.ControlWord"},
	{old: "PUMP_Reference1", new: "PUMP.Cmd.Reference1"},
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
	got, n, manual := rewriteSource(src, testRenames, false)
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
	if got, n, _ := rewriteSource(ld, testRenames, false); n != 1 || !strings.Contains(got, "( PUMP.Cmd.ControlWord )") || !strings.Contains(got, "(* PUMP_ControlWord *)") {
		t.Errorf("ladder: n=%d\n%s", n, got)
	}
}

// A declaration of a command's name cannot be rewritten, and is said.
func TestMigrateRefusesADeclaredCommand(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL\n  PUMP_ControlWord : WORD;\nEND_VAR\nPUMP_ControlWord := 1;\nEND_PROGRAM\n"
	_, _, manual := rewriteSource(src, testRenames, false)
	if len(manual) != 1 || !strings.Contains(manual[0], "line 3") || !strings.Contains(manual[0], "is in a declaration") {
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
	got, n, notes, unplaced, err := rewriteData(src, testRenames, nil)
	if err != nil || len(unplaced) != 0 {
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
	if got, n, _, _, err := rewriteData(js, testRenames, nil); err != nil || n != 2 || !strings.Contains(got, `"bind": "PUMP.Cmd.ControlWord"`) || !strings.Contains(got, `"PUMP_ControlWord2"`) {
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
	// A manifest loaded with -m is not nautilus.yaml: migrate there is not
	// what the hint should say.
	m, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if err := os.WriteFile(filepath.Join(dir, "field.yaml"), m, 0o644); err != nil {
		t.Fatal(err)
	}
	out = captureStdout(t, func() int { runCheck([]string{"-m", "field.yaml", dir}); return 0 })
	if strings.Contains(out, "naut devices migrate") {
		t.Errorf("a -m manifest is told to run migrate:\n%s", out)
	}
	os.Remove(filepath.Join(dir, "field.yaml"))
	if _, code := migrate(t, dir); code != 0 {
		t.Fatal("migrate failed")
	}
	out = captureStdout(t, func() int { runCheck([]string{dir}); return 0 })
	if strings.Contains(out, "naut devices migrate") {
		t.Errorf("members mode still suggests migrate:\n%s", out)
	}
}

// Declarations in any spacing or list, and an SFC association target, are
// refused rather than rewritten into something that does not parse.
func TestMigrateRefusesWhatCannotBecomeAMemberPath(t *testing.T) {
	for what, src := range map[string]string{
		"a list":         "FUNCTION_BLOCK F\nVAR_INPUT\n  PUMP_Reference1, Other : INT;\nEND_VAR\nEND_FUNCTION_BLOCK\n",
		"no spaces":      "PROGRAM P\nVAR_EXTERNAL\n  PUMP_ControlWord:WORD;\nEND_VAR\nEND_PROGRAM\n",
		"a struct field": "TYPE T : STRUCT\n  PUMP_ControlWord : WORD;\nEND_STRUCT; END_TYPE\n",
		"a label":        "PROGRAM P\nCASE x OF\n  PUMP_ControlWord: y := 1;\nEND_CASE;\nEND_PROGRAM\n",
		"an association": "PROGRAM P\nSFC\n  STEP s1 (* x *)\n    R PUMP_ControlWord;\nEND_PROGRAM\n",
	} {
		if _, _, manual := rewriteSource(src, testRenames, false); len(manual) != 1 {
			t.Errorf("%s: manual = %v for\n%s", what, manual, src)
		}
	}
	// A use outside a declaration is still rewritten in the same file.
	src := "PROGRAM P\nVAR\n  a : INT;\nEND_VAR\nPUMP_ControlWord := 1;\nEND_PROGRAM\n"
	if got, n, manual := rewriteSource(src, testRenames, false); n != 1 || len(manual) != 0 || !strings.Contains(got, "PUMP.Cmd.ControlWord := 1;") {
		t.Errorf("after a VAR block: n=%d manual=%v\n%s", n, manual, got)
	}
}

// Data files: a name that is words (a label, a tag's own name) is listed and
// kept; every document is read; a column after a multi-byte character is
// placed; a use that cannot be placed refuses.
func TestMigrateDataFilesEdgeCases(t *testing.T) {
	src := "a: 1\n---\nwrite: PUMP_ControlWord\n---\nlabel: PUMP_ControlWord\nname: PUMP_ControlWord\n"
	got, n, notes, _, err := rewriteData(src, testRenames, nil)
	if err != nil || n != 1 || !strings.Contains(got, "write: PUMP.Cmd.ControlWord") || !strings.Contains(got, "label: PUMP_ControlWord\nname: PUMP_ControlWord") || len(notes) != 2 {
		t.Errorf("multi-document: n=%d err=%v notes=%v\n%s", n, err, notes, got)
	}
	u := `{"label": "x", "ü": "PUMP_ControlWord", "bind": "PUMP_Reference1"}`
	if got, n, _, unplaced, err := rewriteData(u, testRenames, nil); err != nil || n != 2 || len(unplaced) != 0 || !strings.Contains(got, `"ü": "PUMP.Cmd.ControlWord"`) {
		t.Errorf("unicode: n=%d unplaced=%v err=%v\n%s", n, unplaced, err, got)
	}
}

// The project end to end, with the awkward neighbours: an explicit tags key, a
// second manifest, an untracked file, a page in another language, a nested
// project and an HMI label.
func TestMigrateNeighbours(t *testing.T) {
	dir := migrateProject(t)
	m, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	write := func(name, body string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("nautilus.yaml", strings.Replace(string(m), "devices:", "device-commands: tags\ndevices:", 1))
	write("field.yaml", strings.Replace(string(m), "name: lib", "name: field", 1))
	write("page.ts", "export const bind = 'CONV_ControlWord';\n")
	write("hmi/screen.json", `{"label": "CONV_ControlWord", "bind": "CONV_ControlWord"}`)
	write("nested/nautilus.yaml", "name: other\n")
	write("nested/x.st", "PROGRAM X\nCONV_ControlWord := 1;\nEND_PROGRAM\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "neighbours")
	// An untracked source that uses a command, and then an untracked
	// manifest, each stop the migration: they would not be in the commit.
	before := readAll(t, dir)
	for name, body := range map[string]string{
		"untracked.st": "PROGRAM U\nCONV_ControlWord := 1;\nEND_PROGRAM\n",
		"field2.yaml":  strings.Replace(string(m), "name: lib", "name: field2", 1),
	} {
		write(name, body)
		if _, code := migrate(t, dir); code == 0 {
			t.Fatalf("migrate passed an untracked %s", name)
		}
		if got := readAll(t, dir); len(got) != len(before)+1 {
			t.Fatalf("migrate wrote files before refusing untracked %s", name)
		}
		os.Remove(filepath.Join(dir, name))
	}
	// An untracked file that does not use one is no matter.
	write("untracked2.st", "PROGRAM U2\nEND_PROGRAM\n")

	out, code := migrate(t, dir)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	after := readAll(t, dir)
	if strings.Count(after["nautilus.yaml"], "device-commands:") != 1 || !strings.Contains(after["nautilus.yaml"], "device-commands: members") {
		t.Errorf("an explicit tags key:\n%s", after["nautilus.yaml"])
	}
	if !strings.Contains(after["field.yaml"], "device-commands: members") {
		t.Errorf("the second manifest was left behind:\n%s", after["field.yaml"])
	}
	if after["page.ts"] != "export const bind = 'CONV_ControlWord';\n" || !strings.Contains(out, "page.ts:1: mentions conv_controlword") {
		t.Errorf("a page in another language: %q\n%s", after["page.ts"], out)
	}
	if !strings.Contains(after["hmi/screen.json"], `"label": "CONV_ControlWord", "bind": "CONV.Cmd.ControlWord"`) {
		t.Errorf("a label is not a use:\n%s", after["hmi/screen.json"])
	}
	if after["nested/x.st"] != "PROGRAM X\nCONV_ControlWord := 1;\nEND_PROGRAM\n" {
		t.Errorf("a nested project was rewritten:\n%s", after["nested/x.st"])
	}
	for _, n := range []string{"nautilus.yaml", "field.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, n+".migrate-tmp")); err == nil {
			t.Errorf("a temporary file is left for %s", n)
		}
	}
	// (the files migrate leaves on purpose would fail the check themselves)
	os.RemoveAll(filepath.Join(dir, "nested"))
	var code2 int
	if o := captureStdout(t, func() int { code2 = runCheck([]string{"-m", "field.yaml", dir}); return code2 }); code2 != 0 {
		t.Errorf("the second manifest does not check after the migration (%d):\n%s", code2, o)
	}
}

// The ways an SFC association can name a target, an alarm on a command, and a
// key spelled otherwise, which migrate must refuse or replace rather than
// leave a project that does not load.
func TestMigrateRefusesAssociationsAndAlarmsOnCommands(t *testing.T) {
	for what, src := range map[string]string{
		"timed":     "PROGRAM P\nSFC\n  STEP s1\n    D PUMP_ControlWord(T#3S);\nEND_PROGRAM\n",
		"iec form":  "PROGRAM P\nSFC\n  STEP s1\n    PUMP_ControlWord(N);\nEND_PROGRAM\n",
		"with time": "PROGRAM P\nSFC\n  STEP s1\n    PUMP_ControlWord(D, T#3S);\nEND_PROGRAM\n",
	} {
		if _, _, manual := rewriteSource(src, testRenames, true); len(manual) != 1 {
			t.Errorf("%s: manual = %v", what, manual)
		}
	}
	// A call or an assignment in an SFC action body is not an association.
	body := "PROGRAM P\nSFC\n  ACTION a1:\n    PUMP_ControlWord := 1;\n    Foo(PUMP_ControlWord);\n  END_ACTION\nEND_PROGRAM\n"
	if _, n, manual := rewriteSource(body, testRenames, true); len(manual) != 0 || n != 2 {
		t.Errorf("an action body: n=%d manual=%v", n, manual)
	}
	alarm := "alarms:\n  defs:\n    - { id: V1, tag: PUMP_ControlWord, priority: high }\n"
	if _, _, _, unplaced, _ := rewriteData(alarm, testRenames, nil); len(unplaced) != 1 || !strings.Contains(unplaced[0], "an alarm on the command") {
		t.Errorf("an alarm on a command: unplaced = %v", unplaced)
	}
	for _, key := range []string{"device-commands : tags\n", "\"device-commands\": tags\n", "device-commands: tags # old\n", "device-commands: tags\r\n"} {
		got, ok := setDeviceCommands("name: x\n" + key + "devices:\n  - {}\n")
		if !ok || strings.Count(got, "device-commands") != 1 || !strings.Contains(got, "device-commands: members") {
			t.Errorf("%q: %q", key, got)
		}
	}
}

// The report says what moves outside the project for a project that publishes
// Sparkplug: the commands disappear, devices are at node level, members carry
// Quality.
func TestMigrateReportSaysWhatMovesInSparkplug(t *testing.T) {
	var b bytes.Buffer
	m := &project.Manifest{Sparkplug: &project.SparkplugConfig{}}
	printMigrateReport(&b, m, []rename{{"PUMP_ControlWord", "PUMP.Cmd.ControlWord", false}}, nil)
	out := b.String()
	for _, want := range []string{"PUMP_ControlWord) disappear", "gains a Cmd group", "node's level", "Quality property", "__Online"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	b.Reset()
	printMigrateReport(&b, &project.Manifest{}, nil, nil)
	if strings.Contains(b.String(), "Sparkplug") {
		t.Errorf("a project with no sparkplug: is told of Sparkplug:\n%s", b.String())
	}
}

// A migrated device with an event: command gets the force-release line; one
// without does not.
func TestMigrateReportSaysWhatChangesForAnEventCommand(t *testing.T) {
	const line = "Releasing a force on an event command no longer repeats a press"
	var b bytes.Buffer
	printMigrateReport(&b, &project.Manifest{}, []rename{{"PUMP_Reset", "PUMP.Cmd.Reset", true}, {"PUMP_ControlWord", "PUMP.Cmd.ControlWord", false}}, nil)
	if !strings.Contains(b.String(), line) || !strings.Contains(b.String(), "in tags mode, a command pressed, then forced off, then released was sent again as if pressed; in members mode the device stays off.") {
		t.Errorf("the report lacks the event-command line:\n%s", b.String())
	}
	b.Reset()
	printMigrateReport(&b, &project.Manifest{}, []rename{{"PUMP_ControlWord", "PUMP.Cmd.ControlWord", false}}, nil)
	if strings.Contains(b.String(), line) {
		t.Errorf("a project with no event command is told about one:\n%s", b.String())
	}
	if !strings.Contains(b.String(), "Run naut check and naut test") {
		t.Errorf("the report lost its closing line:\n%s", b.String())
	}
}

// The renames carry which commands are events: a profile point's event: key.
func TestCommandRenamesCarryEvent(t *testing.T) {
	fsys := fstest.MapFS{"profiles/x.yaml": {Data: []byte(`profile: x
protocol: modbus
docs: [{ id: d, title: t }]
points:
  - { name: Reset, type: BOOL, table: coil, address: 0, writable: true, event: true, doc: d }
  - { name: Run,   type: BOOL, table: coil, address: 1, writable: true, doc: d }
`)}}
	set, err := devbind.Resolve(fsys, []devbind.Device{{Name: "D", Profile: "x", Endpoint: "192.0.2.1"}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range commandRenames(set) {
		got[r.old] = r.event
	}
	if !got["D_Reset"] || got["D_Run"] || len(got) != 2 {
		t.Errorf("renames = %v, want only D_Reset an event", got)
	}
}
