package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/importer"
)

// The pull record after a deploy (#2153): a project written by hand goes to
// the controller, somebody changes it there, and the next pull knows who.

// handProject is a project written by hand whose controller, once a
// download or an online edit is made, runs what built says.
type handProject struct {
	t     *testing.T
	f     *fakeLogixd
	url   string
	dir   string
	built string
}

func newHandProject(t *testing.T) *handProject {
	t.Helper()
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	h := &handProject{t: t, built: builtTimerFill(t, timerFillSrc)}
	f, url, stop := newFakeLogixd(t)
	t.Cleanup(stop)
	h.f, h.url = f, url
	h.dir = writesFillProject(t, url, "allowed", withDownloads(auditPathLine))
	h.write(timerFillSrc)
	f.controllerL5X, f.mode = emptyLine, "Program"
	f.hook = func(r *http.Request) {
		if r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/download") || strings.HasSuffix(r.URL.Path, "/import-rungs")) && f.importFails == nil {
			f.controllerL5X = h.built
		}
	}
	return h
}

func (h *handProject) write(src string) { writeFiles2(h.t, h.dir, map[string]string{"Fill.ld": src}) }

func (h *handProject) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(h.dir, name))
	return string(b)
}

// pull is a pull into the project, from what the controller holds.
func (h *handProject) pull(args ...string) (pulled, int) {
	h.t.Helper()
	return pullOf(h.t, h.url, h.dir, args...)
}

func pullOf(t *testing.T, url, dir string, args ...string) (pulled, int) {
	t.Helper()
	code := 0
	out := captureStdout(t, func() int {
		_, code = captureStderr(t, func() int {
			return runLogixPull(append([]string{"--agent", url, "--project", dir, "--json"}, args...))
		})
		return code
	})
	var p pulled
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("stdout is not a JSON object: %v\n%s", err, out)
	}
	return p, code
}

// details is what a pull says of one file.
func (p pulled) details(name string) string {
	for _, it := range p.Items {
		if it.Name == name {
			return strings.Join(it.Details, "\n")
		}
	}
	return ""
}

// said is a pull for a failure message, without its diff.
func said(p pulled) string {
	p.Diff = nil
	b, _ := json.MarshalIndent(p, "", " ")
	return string(b)
}

// download is a verified naut logix deploy --download of src.
func (h *handProject) download(src string) {
	h.t.Helper()
	h.write(src)
	h.built, h.f.mode = builtTimerFill(h.t, src), "Program"
	args := withPlan(h.t, h.dir, "--download", "--yes", "--program-mode", "--confirm", "Line", "--agent", h.url)
	if out, errOut, code := deployOnline(h.t, h.url, h.dir, args...); code != 0 {
		h.t.Fatalf("download: exit %d\n%s%s", code, out, errOut)
	}
	h.f.mode = "Run"
}

// online is a verified naut logix deploy --online of src.
func (h *handProject) online(src string) string {
	h.t.Helper()
	h.write(src)
	h.built = builtTimerFill(h.t, src)
	out, errOut, code := deployOnline(h.t, h.url, h.dir, "--online")
	if code != 0 {
		h.t.Fatalf("online edit: exit %d\n%s%s", code, out, errOut)
	}
	return out + errOut
}

// warm is a verified online edit of src from the editor.
func (h *handProject) warm(src string) string {
	h.t.Helper()
	h.write(src)
	h.built = builtTimerFill(h.t, src)
	var lines []string
	var err error
	captureStderr(h.t, func() int {
		pl, release := servePlane(h.t, h.dir, h.url)
		defer release()
		_, err = pl.Deploy(context.Background(), src, func(l string) { lines = append(lines, l) })
		return 0
	})
	if err != nil {
		h.t.Fatalf("warm edit: %v\n%s", err, strings.Join(lines, "\n"))
	}
	return strings.Join(lines, "\n")
}

// laterScan is the controller some scans later: every plain value moved, no
// timer's preset.
func laterScan(t *testing.T, doc string) string {
	t.Helper()
	out := strings.NewReplacer(`DataType="DINT" Radix="Decimal" Value="0"/>`, `DataType="DINT" Radix="Decimal" Value="41"/>`,
		`<DataValue DataType="BOOL" Radix="Decimal" Value="0"/>`, `<DataValue DataType="BOOL" Radix="Decimal" Value="1"/>`).Replace(doc)
	if out == doc {
		t.Fatal("no value to move in the build")
	}
	return out
}

// Whichever way the program went to the controller, a pull with nothing
// changed there writes no project file and leaves the record as it was, over
// and over; then a preset changed in Studio is put into its rung, and nothing
// else of the file changes.
func TestLogixPullAfterADeploy(t *testing.T) {
	for _, c := range []struct {
		name string
		send func(h *handProject)
	}{
		{"download", func(h *handProject) { h.download(timerFillEdited) }},
		{"online edit", func(h *handProject) { h.download(timerFillSrc); h.online(timerFillEdited) }},
		{"editor online edit", func(h *handProject) { h.download(timerFillSrc); h.warm(timerFillEdited) }},
		{"editor download", func(h *handProject) {
			h.write(timerFillEdited)
			h.built = builtTimerFill(h.t, timerFillEdited)
			captureStderr(h.t, func() int {
				pl, release := servePlane(h.t, h.dir, h.url)
				defer release()
				if _, err := pl.Download(context.Background(), timerFillEdited, facade.DownloadOptions{ProgramMode: true, Confirm: "Line"}, func(string) {}); err != nil {
					h.t.Error(err)
				}
				return 0
			})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHandProject(t)
			c.send(h)
			if h.read("Fill.ld") != timerFillEdited {
				t.Fatal("the deploy changed the program")
			}
			h.f.controllerL5X = laterScan(t, h.built)
			tree := treeOf(t, h.dir)
			for i := 1; i <= 2; i++ {
				p, code := h.pull()
				if code != 0 || p.verdict("Fill.ld") != "SAME" || p.verdict("tags/logix.yaml") != "SAME" || len(p.Warnings) != 0 {
					t.Fatalf("pull %d with nothing changed: exit %d\n%s", i, code, said(p))
				}
				if !pullSameTree(tree, treeOf(t, h.dir)) {
					t.Fatalf("pull %d with nothing changed changed the project:\n%s", i, h.read(pullRecordName))
				}
			}

			h.f.controllerL5X = laterScan(t, strings.NewReplacer("[0,2000,0]", "[0,5000,0]", `Name="PRE" DataType="DINT" Radix="Decimal" Value="2000"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"`).Replace(h.built))
			p, code := h.pull()
			if code != 0 || p.verdict("Fill.ld") != "TAKEN" || p.verdict("tags/logix.yaml") != "SAME" {
				t.Fatalf("pull of a preset changed in Studio: exit %d\n%s", code, said(p))
			}
			if want := strings.Replace(timerFillEdited, "RUNG wait Start d:TON(PT := T#2S) ( Done )", "RUNG wait\n    Start d:TON(PT := T#5S) ( Done )", 1); h.read("Fill.ld") != want {
				t.Fatalf("Fill.ld:\n%s\nwant:\n%s", h.read("Fill.ld"), want)
			}
			if p, code = h.pull(); code != 0 || p.verdict("Fill.ld") != "SAME" {
				t.Fatalf("the pull after it: exit %d\n%s", code, said(p))
			}
		})
	}
}

// The change put in by hand: the next pull sees both
// sides hold it, keeps the project's text, and knows the next change again.
func TestLogixPullTakesAChangePutInByHand(t *testing.T) {
	h := newHandProject(t)
	h.download(timerFillSrc)
	h.f.controllerL5X = tuned(t, h.built)
	mine := strings.Replace(timerFillSrc, "T#2S", "T#7S", 1)
	h.write(mine)
	if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "SAME" || h.read("Fill.ld") != mine {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
	h.f.controllerL5X = h.built // back at 2000 in Studio: a change on the controller only
	if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "TAKEN" || !strings.Contains(h.read("Fill.ld"), "T#2S") {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
}

// Edited after the deploy, the controller as it was: kept, and the record
// says still what was deployed. Both changed: stopped, --take or not.
func TestLogixPullAfterADeployProjectEdited(t *testing.T) {
	h := newHandProject(t)
	h.download(timerFillSrc)
	h.write(timerFillEdited)
	tree := treeOf(t, h.dir)
	if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "KEPT" || !pullSameTree(tree, treeOf(t, h.dir)) {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
	h.f.controllerL5X = tuned(t, h.built)
	for _, args := range [][]string{nil, {"--take", "Fill.ld"}} {
		if p, code := h.pull(args...); code != exitPullStopped || !strings.Contains(p.details("Fill.ld"), "changed on both sides") || !pullSameTree(tree, treeOf(t, h.dir)) {
			t.Fatalf("%v: exit %d\n%s", args, code, said(p))
		}
	}
	if p, code := h.pull("--take", "Nothing.ld"); code != exitPullStopped || p.verdict("Nothing.ld") != "STOPPED" {
		t.Errorf("--take of no such file: exit %d\n%s", code, said(p))
	}
}

// A deploy that did not go leaves the record byte for byte.
func TestLogixPullRecordAfterARefusedDeploy(t *testing.T) {
	h := newHandProject(t)
	h.download(timerFillSrc)
	was := h.read(pullRecordName)
	h.write(timerFillEdited)
	for name, fails := range map[string]map[string]any{"refused": sdkRefused, "in doubt": sdkStopped} {
		h.f.importFails = fails
		if _, _, code := deployOnline(t, h.url, h.dir, "--online"); code == 0 {
			t.Fatalf("%s: exit 0", name)
		}
		if h.read(pullRecordName) != was {
			t.Errorf("%s: the record changed", name)
		}
	}
	h.f.importFails = nil
	if _, _, code := deployOnline(t, h.url, h.dir); code != 0 || h.read(pullRecordName) != was {
		t.Errorf("a preview (exit %d) changed the record", code)
	}
}

// A project with no record, deployed onto a controller that runs it already:
// nothing is sent, and the record is made all the same.
func TestLogixPullRecordWithNothingToSend(t *testing.T) {
	h := newHandProject(t)
	h.f.controllerL5X, h.f.mode = laterScan(t, h.built), "Run"
	out, errOut, code := deployOnline(t, h.url, h.dir, "--online")
	if code != 0 || imported(h.f) || h.read(pullRecordName) == "" {
		t.Fatalf("exit %d, imported %v\n%s%s", code, imported(h.f), out, errOut)
	}
	if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "SAME" || p.verdict("tags/logix.yaml") != "SAME" || len(p.Written) != 1 {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
}

// A preset tuned on the controller, which an online edit keeps, is not taken
// into the record: the next pull still shows it.
func TestLogixPullRecordKeepsATuneInSight(t *testing.T) {
	for name, send := range map[string]func(h *handProject, src string) string{"command": (*handProject).online, "editor": (*handProject).warm} {
		t.Run(name, func(t *testing.T) {
			h := newHandProject(t)
			h.download(timerFillSrc)
			h.f.controllerL5X = tuned(t, h.built)
			h.f.hook = func(r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
					h.f.controllerL5X = tuned(t, h.built)
				}
			}
			if out := send(h, timerFillEdited); !strings.Contains(out, "differ in Fill.ld, so logix-pulled.json does not take it") {
				t.Errorf("no line says the record leaves it:\n%s", out)
			}
			if p, code := h.pull(); code != exitPullStopped || p.verdict("Fill.ld") != "STOPPED" {
				t.Fatalf("exit %d\n%s", code, said(p))
			}
		})
	}
}

// A preset no literal in the project states: changed in Studio, it is said.
func TestLogixPullSaysAPresetNoFileStates(t *testing.T) {
	src := strings.Replace(timerFillSrc, "T#2S", "Delay", 1)
	src = strings.Replace(src, "    d : TON;\n", "    d : TON;\n    Delay : TIME := T#2S;\n", 1)
	h := newHandProject(t)
	h.download(src)
	h.f.controllerL5X = h.built
	p, code := h.pull()
	if code != 0 || len(p.Warnings) != 0 {
		t.Fatalf("nothing changed: exit %d\n%s", code, said(p))
	}
	pre := presetOf(t, h.built)
	h.f.controllerL5X = strings.Replace(h.built, `Name="PRE" DataType="DINT" Radix="Decimal" Value="`+pre+`"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="9100"`, 1)
	file := h.read("Fill.ld")
	p, code = h.pull()
	if code != 0 || p.verdict("Fill.ld") != "SAME" || h.read("Fill.ld") != file {
		t.Fatalf("a preset no file states: exit %d\n%s", code, said(p))
	}
	if !slices.ContainsFunc(p.Warnings, func(w string) bool {
		return strings.Contains(w, "Fill.d.PRE was "+pre) && strings.Contains(w, "is 9100 now")
	}) {
		t.Fatalf("the preset is not said\n%s", said(p))
	}
}

func presetOf(t *testing.T, doc string) string {
	t.Helper()
	_, rest, ok := strings.Cut(doc, `Name="PRE" DataType="DINT" Radix="Decimal" Value="`)
	if !ok {
		t.Fatal("no preset in the build")
	}
	v, _, _ := strings.Cut(rest, `"`)
	return v
}

// A tag changed in Studio stops the pull of a project that declares its tags
// itself, naming the tag; its value alone does not.
func TestLogixPullAfterADeployTagChanged(t *testing.T) {
	h := newHandProject(t)
	h.download(timerFillSrc)
	i := strings.Index(h.built, `<Tag Name="Count"`)
	if i < 0 {
		t.Fatal("no tag Count in the build")
	}
	h.f.controllerL5X = h.built[:i] + studioTag + h.built[i:]
	tree := treeOf(t, h.dir)
	p, code := h.pull()
	if code != exitPullStopped || p.verdict("tags/logix.yaml") != "STOPPED" || !strings.Contains(p.details("tags/logix.yaml"), "AddedInStudio") || p.verdict("Fill.ld") != "SAME" {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
	if !pullSameTree(tree, treeOf(t, h.dir)) {
		t.Fatal("a stopped pull changed the project")
	}
}

// A project saved while the deploy ran is not recorded as deployed.
func TestLogixPullRecordNotOfALaterSave(t *testing.T) {
	h := newHandProject(t)
	h.download(timerFillSrc)
	was, hook := h.read(pullRecordName), h.f.hook
	h.f.hook = func(r *http.Request) {
		hook(r)
		if strings.HasSuffix(r.URL.Path, "/import-rungs") {
			h.write(timerFillEdited + "\n")
		}
	}
	if out := h.online(timerFillEdited); h.read(pullRecordName) != was || !strings.Contains(out, "logix-pulled.json is not updated") {
		t.Errorf("the record took a file that was not deployed:\n%s", out)
	}
}

// What an import drops of a file's values, and what it keeps.
func TestPullShape(t *testing.T) {
	for _, c := range []struct {
		name, file, a, b string
		same             bool
	}{
		{"a tag's value", "tags/logix.yaml", "- { name: A, role: state, type: DINT, init: 1 }", "- { name: A, role: state, type: DINT, init: 2 }", true},
		{"a tag's type", "tags/logix.yaml", "- { name: A, role: state, type: DINT, init: 1 }", "- { name: A, role: state, type: INT, init: 1 }", false},
		{"a comment", "tags/logix.yaml", "- { name: A, role: state, type: DINT, init: 1 }", "# mine\n- { name: A, role: state, type: DINT, init: 1 }", false},
		{"a comment on a value", "tags/logix.yaml", "- name: A\n  init: 1\n", "- name: A\n  init: 1 # mine\n", false},
		{"a style", "tags/logix.yaml", "- { name: A, role: state, type: DINT }", "- name: A\n  role: state\n  type: DINT\n", false},
		{"where it is from", "Fill.ld", "(* @allow LD001: imported from up.L5X by `naut logix import`; delete this line to lint it *)\nLD\n", "(* @allow LD001: imported from pull from Line by `naut logix import`; delete this line to lint it *)\nLD\n", true},
		{"an implied type", "tags/logix.yaml", "- { name: A, role: state, init: 1 }", "- { name: A, role: state, init: true }", false},
		{"an alias", "tags/logix.yaml", "- { name: A, role: input, alias: \"Local:1:I.Data.0\" }", "- { name: A, role: input, alias: \"Local:1:I.Data.1\" }", false},
		{"a variable's value", "Fill.ld", "VAR\n  A : DINT := 1;\nEND_VAR\n", "VAR\n  A : DINT;\nEND_VAR\n", true},
		{"a constant", "Fill.ld", "VAR CONSTANT\n  A : DINT := 1;\nEND_VAR\n", "VAR CONSTANT\n  A : DINT := 2;\nEND_VAR\n", false},
		{"a block's settings", "Fill.fbd", "VAR\n  T : TONR := (PT := T#1S);\nEND_VAR\n", "VAR\n  T : TONR := (PT := T#2S);\nEND_VAR\n", false},
		{"a statement", "Fill.st", "VAR\n  A : DINT;\nEND_VAR\nA := 1;\n", "VAR\n  A : DINT;\nEND_VAR\nA := 2;\n", false},
		{"a block's default", "lib/B.ld", "VAR_INPUT\n  A : DINT := 1;\nEND_VAR\n", "VAR_INPUT\n  A : DINT := 2;\nEND_VAR\n", false},
		{"a kept tag's data", "definitions.L5X", "<Tag Name=\"A\"><Data Format=\"L5K\">1</Data></Tag>", "<Tag Name=\"A\"><Data Format=\"L5K\">2</Data></Tag>", true},
		{"a definition", "definitions.L5X", "<DataType Name=\"A\"/>", "<DataType Name=\"B\"/>", false},
	} {
		if got := pullShape(c.file, []byte(c.a)) == pullShape(c.file, []byte(c.b)); got != c.same {
			t.Errorf("%s: the same %v, want %v", c.name, got, c.same)
		}
	}
}

// studioEdit changes the text of one routine on the controller.
func studioEdit(t *testing.T, doc, routine, old, new string) string {
	t.Helper()
	_, el := routineEl(t, []byte(doc), routine)
	if strings.Count(el, old) != 1 || strings.Count(doc, el) != 1 {
		t.Fatalf("%q is in routine %s %d times:\n%s", old, routine, strings.Count(el, old), el)
	}
	return strings.Replace(doc, el, strings.Replace(el, old, new, 1), 1)
}

// A download of a recorded project leaves a routine only Studio changed as
// it is. The record takes what was sent and not that change: the next pull
// takes it, and says the sent routine is the same.
func TestLogixPullAfterARecordedDownloadKeepsAStudioChangeInSight(t *testing.T) {
	up := splitUpload(t)
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	d.running = studioEdit(t, d.running, "Manual", "OTE(Lamp)", "OTL(Lamp)")
	name, token, _ := d.plan(proj)
	stdout, stderr, code := d.confirm(proj, name, token)
	if code != 0 || d.downloads != 1 || !strings.Contains(d.running, "OTL(Lamp)") {
		t.Fatalf("exit %d, %d download(s)\n%s%s", code, d.downloads, stdout, stderr)
	}
	if !strings.Contains(stderr, "differ in Line_Manual.ld, so logix-pulled.json does not take it") {
		t.Errorf("no line says the record leaves Line_Manual.ld:\n%s", stderr)
	}
	calc, _ := os.ReadFile(filepath.Join(proj, "Line_Calc.st"))
	manual, _ := os.ReadFile(filepath.Join(proj, "Line_Manual.ld"))
	p, code := pullOf(t, d.url, proj)
	if code != 0 || p.verdict("Line_Calc.st") != "SAME" || p.verdict("Line_Manual.ld") != "TAKEN" {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
	if now, _ := os.ReadFile(filepath.Join(proj, "Line_Calc.st")); string(now) != string(calc) {
		t.Error("the pull rewrote the routine the project sent")
	}
	if now, _ := os.ReadFile(filepath.Join(proj, "Line_Manual.ld")); string(now) == string(manual) {
		t.Error("Studio's change is not in the project")
	}
}

// An online edit of one routine, from the command and from the editor,
// records that routine alone.
func TestLogixPullAfterARecordedOnlineEdit(t *testing.T) {
	for _, how := range []string{"command", "editor"} {
		t.Run(how, func(t *testing.T) {
			up := splitUpload(t)
			proj := lineProject(t, up)
			f := newLineController(t, up)
			was, err := readPullRecord(proj)
			if err != nil || was == nil {
				t.Fatalf("the import left no record: %v", err)
			}
			editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
			f.running = studioEdit(t, f.running, "Manual", "OTE(Lamp)", "OTL(Lamp)")
			if how == "command" {
				if stdout, stderr, code := f.edit(proj, "--routine", "Line/Ladder"); code != 0 {
					t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
				}
			} else {
				plan, sent := linePlane(t, f, proj)
				ep, err := plan("Line/Ladder")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := sendPlan(ep, sent); err != nil {
					t.Fatal(err)
				}
			}
			now, err := readPullRecord(proj)
			if err != nil {
				t.Fatal(err)
			}
			for name, sum := range now.Files {
				if changed := sum != was.Files[name]; changed != (name == "Line_Ladder.ld") {
					t.Errorf("%s: changed in the record %v", name, changed)
				}
			}
			if len(now.Project) != 1 || now.Project["Line_Ladder.ld"] == "" {
				t.Errorf("an online edit of Line/Ladder recorded %v", now.Project)
			}
			p, code := pullOf(t, f.url, proj)
			if code != 0 || p.verdict("Line_Ladder.ld") != "SAME" || p.verdict("Line_Manual.ld") != "TAKEN" {
				t.Fatalf("exit %d\n%s", code, said(p))
			}
		})
	}
}

const studioTag = `<Tag Name="AddedInStudio" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="0"/></Data></Tag>`

// A tag added in Studio before a download, which leaves it there, is not
// taken into the record either: after an import, and after a download. The
// comparison calls a DINT a difference, and a LINT, which nautilus cannot
// write, not carried.
func TestLogixPullAfterARecordedDownloadKeepsAStudioTagInSight(t *testing.T) {
	for _, c := range []struct {
		before int
		typ    string
	}{{0, "DINT"}, {1, "DINT"}, {0, "LINT"}, {1, "LINT"}} {
		before := c.before
		up := splitUpload(t)
		proj := downloadProject(t, up)
		d := newLineDownloader(t, up)
		send := func(from, to string) {
			editProject(t, proj, "Line_Calc.st", from, to)
			name, token, _ := d.plan(proj)
			if stdout, stderr, code := d.confirm(proj, name, token); code != 0 {
				t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
			}
		}
		if before == 1 {
			send("1000", "1500")
		}
		i := strings.Index(d.running, "<Programs")
		j := strings.LastIndex(d.running[:i], "</Tags>")
		if j < 0 {
			t.Fatal("no controller tags in the upload")
		}
		d.running = d.running[:j] + strings.ReplaceAll(studioTag, "DINT", c.typ) + d.running[j:]
		send(map[int]string{0: "1000", 1: "1500"}[before], "2000")
		p, _ := pullOf(t, d.url, proj)
		if v := p.verdict("tags/logix.yaml"); v != "TAKEN" && v != "STOPPED" {
			t.Errorf("after %d download(s): the %s tag added in Studio is hidden: %s\n%s", before, c.typ, v, said(p))
		}
	}
}

// A comment changed in Studio is a change: taken, not called the same.
func TestLogixPullAfterADeployCommentChanged(t *testing.T) {
	h := newHandProject(t)
	h.download(strings.Replace(timerFillSrc, "RUNG step Start", "RUNG step (* Step on *) Start", 1))
	if !strings.Contains(h.built, "Step on") {
		t.Fatal("no comment in the build")
	}
	h.f.controllerL5X = strings.Replace(h.built, "Step on", "Step off", 1)
	if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "TAKEN" || !strings.Contains(h.read("Fill.ld"), "RUNG step (* Step off *)") {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
}

// A project that never was deployed and holds what the controller does, as
// Logix Designer 38 exports it, needs no record to be told the same.
func TestLogixPullWithoutARecordOntoTheSame(t *testing.T) {
	h := newHandProject(t)
	h.f.controllerL5X = strings.ReplaceAll(laterScan(t, h.built), `ExternalAccess="Read/Write"`, `ExternalAccess="Read/Write" OpcUaAccess="None"`)
	if !strings.Contains(h.f.controllerL5X, "OpcUaAccess") {
		t.Fatal("no tag in the build to give the attribute")
	}
	for i := 1; i <= 2; i++ {
		if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "SAME" || p.verdict("tags/logix.yaml") != "SAME" || h.read("Fill.ld") != timerFillSrc || h.read("tags/logix.yaml") != "" {
			t.Fatalf("pull %d: exit %d\n%s", i, code, said(p))
		}
	}
}

// The attribute Logix Designer 38 adds to a tag does not hide a change made
// to that same tag: its description, here.
func TestLogixPullOffAttributeDoesNotHideAChange(t *testing.T) {
	h := newHandProject(t)
	h.f.controllerL5X = strings.ReplaceAll(h.built, `ExternalAccess="Read/Write"`, `ExternalAccess="Read/Write" OpcUaAccess="None"`)
	i := strings.Index(h.f.controllerL5X, `<Tag Name="Count"`)
	if i < 0 {
		t.Fatal("no tag Count in the build")
	}
	j := i + strings.Index(h.f.controllerL5X[i:], ">") + 1
	if strings.HasPrefix(strings.TrimSpace(h.f.controllerL5X[j:]), "<Description>") {
		t.Fatal("Count has a description already")
	}
	h.f.controllerL5X = h.f.controllerL5X[:j] + "<Description><![CDATA[Said in Studio]]></Description>" + h.f.controllerL5X[j:]
	if p, code := h.pull(); code != exitPullStopped || p.verdict("tags/logix.yaml") == "SAME" {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
}

// A record from before deploys wrote it (files alone) still reads: what is as
// the import left it is the same, and a change on the controller is taken.
func TestLogixPullReadsARecordWithFilesAlone(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	f := newLineController(t, up)
	rec, err := readPullRecord(proj)
	if err != nil || rec == nil {
		t.Fatalf("no record: %v", err)
	}
	old, _ := json.Marshal(map[string]any{"about": rec.About, "controller": rec.Controller, "files": rec.Files})
	if err := os.WriteFile(filepath.Join(proj, pullRecordName), old, 0o644); err != nil {
		t.Fatal(err)
	}
	f.running = studioEdit(t, f.running, "Manual", "OTE(Lamp)", "OTL(Lamp)")
	if p, code := pullOf(t, f.url, proj); code != 0 || p.verdict("Line_Manual.ld") != "TAKEN" || p.verdict("Line_Calc.st") != "SAME" {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
}

// Files named otherwise than an import would name them are the same
// routines all the same.
func TestLogixPullAfterADeployOwnFileName(t *testing.T) {
	h := newHandProject(t)
	editFile(t, filepath.Join(h.dir, "nautilus.yaml"), func(s string) string { return strings.Replace(s, "program: Fill.ld", "program: src/filling.ld", 1) })
	os.Remove(filepath.Join(h.dir, "Fill.ld"))
	if err := os.Mkdir(filepath.Join(h.dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles2(t, h.dir, map[string]string{"src/filling.ld": timerFillSrc})
	h.f.controllerL5X, h.f.mode = h.built, "Run"
	if out, errOut, code := deployOnline(t, h.url, h.dir, "--online"); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	if p, code := h.pull(); code != 0 || p.verdict("src/filling.ld") != "SAME" {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
	h.f.controllerL5X = tuned(t, h.built)
	if p, code := h.pull("--take", "src/filling.ld"); code != 0 || !strings.Contains(h.read("src/filling.ld"), "T#7S") || h.read("Fill.ld") != "" {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
}

// What an import made and nobody touched is the import's own after a deploy
// too, whatever the export was called: a Studio change to it is taken whole.
func TestLogixPullTakesAnImportedFileAfterADeploy(t *testing.T) {
	up := splitUpload(t)
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	name, token, _ := d.plan(proj)
	if stdout, stderr, code := d.confirm(proj, name, token); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	rec, err := readPullRecord(proj)
	if err != nil || rec == nil || len(rec.Project) < 4 {
		t.Fatalf("the record: %v %v", rec, err)
	}
	for f := range rec.Project {
		if b, err := os.ReadFile(filepath.Join(proj, f)); err != nil || handWritten(rec, f, b) {
			t.Errorf("%s counts as written by hand (%v)", f, err)
		}
	}
	d.running = studioEdit(t, d.running, "Logic", `Operand="Flag"`, `Operand="Lamp"`)
	p, code := pullOf(t, d.url, proj)
	if code != 0 || p.verdict("Line_Logic.fbd") != "TAKEN" {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
}

// A tag file somebody wrote comments into is not replaced unasked.
func TestLogixPullKeepsATagFilesComments(t *testing.T) {
	up := splitUpload(t)
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	tags := filepath.Join(proj, "tags", "logix.yaml")
	editFile(t, tags, func(s string) string { return strings.Replace(s, "\n- ", "\n# the mixer's\n- ", 1) })
	mine, _ := os.ReadFile(tags)
	if !strings.Contains(string(mine), "# the mixer's") {
		t.Fatalf("no comment put in:\n%s", mine)
	}
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	name, token, _ := d.plan(proj)
	if stdout, stderr, code := d.confirm(proj, name, token); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	if p, code := pullOf(t, d.url, proj); code != 0 || p.verdict("tags/logix.yaml") != "SAME" {
		t.Fatalf("nothing changed: exit %d\n%s", code, said(p))
	}
	i := strings.Index(d.running, "<Programs")
	j := strings.LastIndex(d.running[:i], "</Tags>")
	d.running = d.running[:j] + studioTag + d.running[j:]
	p, code := pullOf(t, d.url, proj)
	if now, _ := os.ReadFile(tags); code != exitPullStopped || p.verdict("tags/logix.yaml") != "STOPPED" || string(now) != string(mine) ||
		!strings.Contains(p.details("tags/logix.yaml"), "AddedInStudio") || !strings.Contains(p.details("tags/logix.yaml"), "--take tags/logix.yaml") {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
	p, code = pullOf(t, d.url, proj, "--take", "tags/logix.yaml")
	if now, _ := os.ReadFile(tags); code != 0 || !strings.Contains(string(now), "AddedInStudio") {
		t.Fatalf("--take: exit %d\n%s", code, said(p))
	}
}

// A comparison that failed agrees on no file of any kind.
func TestAFailedAgreementAgreesOnNothing(t *testing.T) {
	a := &agreement{failed: os.ErrInvalid}
	for _, f := range []string{"Fill.ld", "tags/logix.yaml", "types/a.st", importer.HardwareFile} {
		if a.file(f, nil) {
			t.Errorf("agrees on %s", f)
		}
	}
}

// The same once the controller has run and its own logic wrote the preset:
// nothing changed. A rung that does change is not put in (the import now writes
// the timer another way): it stops, and put in by hand it is the same.
func TestLogixPullAfterTheLogicWroteAPreset(t *testing.T) {
	src := strings.Replace(handLadder, "T#2S", "Delay", 1)
	src = strings.Replace(src, "    d    : TON;\n", "    d    : TON;\n    Delay : TIME := T#2S;\n", 1)
	h := newHandProject(t)
	h.download(src)
	pre := presetOf(t, h.built)
	ran := strings.Replace(h.built, `Name="PRE" DataType="DINT" Radix="Decimal" Value="`+pre+`"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="2000"`, 1)
	if pre == "2000" || !strings.Contains(h.built, "MOVE(Delay,d.PRE)") {
		t.Fatalf("the logic does not write the preset, %s in the build", pre)
	}
	h.f.controllerL5X = ran
	if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "SAME" || h.read("Fill.ld") != src {
		t.Fatalf("exit %d\n%s", code, said(p))
	}
	h.f.controllerL5X = strings.Replace(ran, stepRung, "XIC(Done)MOVE(2,Step)", 1)
	if p, code := h.pull(); code != exitPullStopped || p.verdict("Fill.ld") != "STOPPED" || h.read("Fill.ld") != src {
		t.Fatalf("with a rung changed: exit %d\n%s\n%s", code, said(p), h.read("Fill.ld"))
	}
	h.write(strings.Replace(src, "Step := 1", "Step := 2", 1))
	if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "SAME" {
		t.Fatalf("put in by hand: exit %d\n%s", code, said(p))
	}
}

// An edit sent from an editor whose text no file holds is not recorded.
func TestLogixPullRecordNotOfUnsavedText(t *testing.T) {
	h := newHandProject(t)
	h.download(timerFillSrc)
	was := h.read(pullRecordName)
	h.built = builtTimerFill(t, timerFillEdited)
	var lines []string
	var err error
	captureStderr(t, func() int {
		pl, release := servePlane(t, h.dir, h.url)
		defer release()
		_, err = pl.Deploy(context.Background(), timerFillEdited, func(l string) { lines = append(lines, l) })
		return 0
	})
	if said := strings.Join(lines, "\n"); err != nil || h.read(pullRecordName) != was || !strings.Contains(said, "not saved in the editor") {
		t.Fatalf("%v\n%s", err, said)
	}
}

// Only a deploy that ended well writes the record, and only one of the whole
// project its presets; one that finds a preset moved by hand says so.
func TestDeployRecordSettles(t *testing.T) {
	src := strings.Replace(timerFillSrc, "T#2S", "Delay", 1)
	src = strings.Replace(src, "    d : TON;\n", "    d : TON;\n    Delay : TIME := T#2S;\n", 1)
	h := newHandProject(t)
	h.download(src)
	pre := presetOf(t, h.built)
	moved := strings.Replace(h.built, `Name="PRE" DataType="DINT" Radix="Decimal" Value="`+pre+`"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="9100"`, 1)
	was := h.read(pullRecordName)
	rep := &deploy.Report{Verified: true, Applied: deploy.Online, Program: "Fill", Routine: "MainRoutine", Held: []byte(moved), Before: []byte(moved)}
	// With no record there, any deploy that counts writes one.
	record := filepath.Join(h.dir, pullRecordName)
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if line, warning := newDeployRecord(h.dir).settle(rep, os.ErrInvalid); line != "" || warning != "" || h.read(pullRecordName) != "" {
		t.Errorf("a deploy that failed wrote the record: %q %q", line, warning)
	}
	writeFiles2(t, h.dir, map[string]string{pullRecordName: was})
	newDeployRecord(h.dir).settle(rep, nil)
	if rec, err := readPullRecord(h.dir); err != nil || rec.Presets["Fill.d.PRE"] != pre {
		t.Errorf("an online edit recorded the presets: %v %v", rec, err)
	}
	h.f.controllerL5X = moved
	out, errOut, code := deployOnline(t, h.url, h.dir, "--online")
	if code != 0 || !strings.Contains(errOut, "Fill.d.PRE was "+pre) || !strings.Contains(errOut, "is 9100 now") {
		t.Errorf("nothing to send, and the preset is not said: exit %d\n%s%s", code, out, errOut)
	}
}
