package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/siemens/tiad"
)

// washST is the program the recorded exports are of (testdata/siemenspull).
const washST = `(* Tank wash: fill, wash, drain, then start again. *)
(* @allow siemens/time-range: the wash time stays under a minute *)
PROGRAM Wash
VAR_EXTERNAL
  Start     : BOOL;
  WashTime  : TIME;
  Remaining : TIME;
  Step      : INT;    (* 1 fill, 2 wash, 3 drain *)
  Valves    : BYTE;
  Washes    : INT;     (* finished washes *)
END_VAR
VAR
  washTimer : TON;
END_VAR

washTimer(IN := Start AND NOT washTimer.Q, PT := WashTime);
Remaining := WashTime - washTimer.ET;
IF washTimer.Q THEN
  Washes := Washes + 1;
END_IF;

IF NOT Start THEN
  Step := 0;
  Valves := 16#00;
ELSIF Remaining > T#20s THEN
  Step := 1;          (* fill: inlet valve *)
  Valves := 16#01;
ELSIF Remaining > T#8s THEN
  Step := 2;          (* wash: inlet and spray *)
  Valves := 16#03;
ELSE
  Step := 3;          (* drain: outlet valve *)
  Valves := 16#04;
END_IF;
END_PROGRAM
`

const washTags = `name: tank-wash
tasks:
  - program: wash.st
    scan: 100ms
tags:
  - {name: Start,     role: state, type: BOOL, init: true}
  - {name: WashTime,  role: state, type: TIME, init: 30s}
  - {name: Remaining, role: state, type: TIME}
  - {name: Step,      role: state, type: INT}
  - {name: Valves,    role: state, type: BYTE}
  - {name: Washes,    role: state, type: INT}
`

// washRig is a pullRig whose project is the one the exports are of.
func washRig(t *testing.T, cpu map[string][]byte) *pullRig {
	t.Helper()
	r := newPullRig(t, cpu)
	m := r.file("nautilus.yaml")
	i := strings.Index(m, "\ntarget:")
	if i < 0 {
		t.Fatalf("no target in %s", m)
	}
	r.put("nautilus.yaml", washTags+m[i+1:])
	r.put("wash.st", washST)
	return r
}

func (r *pullRig) file(name string) string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, name))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func (r *pullRig) put(name, s string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, name), []byte(s), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// take runs a pull that writes and gives its report.
func (r *pullRig) take(want int) (siemensPullReport, string) {
	r.t.Helper()
	out, errs, code := r.pull("--trust-certificate", pullPin, "--json")
	var rep siemensPullReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		r.t.Fatalf("%v: %s%s", err, out, errs)
	}
	if code != want {
		r.t.Fatalf("exit %d, not %d:\n%s%s", code, want, out, errs)
	}
	return rep, errs
}

// TestSiemensPullTakesAHandEdit: the edit someone made in TIA Portal and
// loaded, as TIA exports it: a constant, plain integer arithmetic, a timer
// read directly, a new statement and two comments. It is in the ST, the
// rest of the file is byte for byte what it was, and a second pull finds
// nothing to do.
func TestSiemensPullTakesAHandEdit(t *testing.T) {
	r := washRig(t, pullExports(t, "edited"))
	rep, _ := r.take(0)
	if got := verdicts(rep.Items); got != only("naut_Wash", "TAKEN") {
		t.Fatalf("got %s", got)
	}
	want := strings.NewReplacer(
		"T#8s", "T#10s",
		"IF washTimer.Q THEN\n", "// count direct from the timer\nIF washTimer.Q THEN\n",
		"END_IF;\nEND_PROGRAM", "END_IF;\n(* hand-typed check *)\nStep := Step;\nEND_PROGRAM",
	).Replace(washST)
	if got := r.file("wash.st"); got != want {
		t.Fatalf("wash.st:\n%s", unifiedDiff("want", "got", want, got))
	}
	d := strings.Join(item(t, rep.Items, "naut_Wash").Details, "\n")
	for _, w := range []string{"T#8s becomes T#10s", "64-bit wrap", "read from the timer itself", "comments: "} {
		if !strings.Contains(d, w) {
			t.Errorf("no %q in\n%s", w, d)
		}
	}
	if !slices.Equal(rep.Files, []string{"wash.st"}) {
		t.Errorf("files %q", rep.Files)
	}
	for _, c := range r.calls {
		for _, no := range []string{"/download", "/save", "/software", "/station ", "/compile", "/online"} {
			if strings.Contains(strings.SplitN(c, " {", 2)[0]+" ", no) {
				t.Errorf("the pull called %s", c)
			}
		}
	}
	if n := len(r.downloads()); n != 1 {
		t.Errorf("downloads: %d, want the deploy's one", n)
	}
	r.noSessions()

	before := dirSum(t, r.dir)
	rep, _ = r.take(0)
	if got := verdicts(rep.Items); got != allSame || len(rep.Files) > 0 {
		t.Errorf("a second pull: %s %q", got, rep.Files)
	}
	if dirSum(t, r.dir) != before {
		t.Error("a second pull wrote something")
	}

	// The project moves on: that is no change of the CPU's.
	r.put("wash.st", strings.Replace(want, "Step := 0;", "Step := 9;", 1))
	rep, _ = r.take(0)
	if got := verdicts(rep.Items); got != only("naut_Wash", "KEPT") {
		t.Errorf("edited after the pull: %s", got)
	}
	// And then the CPU too.
	r.fake.SetExportXML(pullExports(t, "deployed"), editExport(t, pullExports(t, "edited"), "naut_Wash", "T#20s", "T#25s"))
	before = dirSum(t, r.dir)
	rep, _ = r.take(exitPullStopped)
	if got := verdicts(rep.Items); got != only("naut_Wash", "STOPPED") || !rep.Stopped {
		t.Errorf("edited on both sides after the pull: %s", got)
	}
	if dirSum(t, r.dir) != before {
		t.Error("a stopped pull wrote something")
	}
	// Only the CPU, after a pull: compared with the pull, not the deploy.
	r.put("wash.st", want)
	rep, _ = r.take(0)
	if got := verdicts(rep.Items); got != only("naut_Wash", "TAKEN") {
		t.Errorf("edited on the CPU after the pull: %s", got)
	}
	if got := r.file("wash.st"); got != strings.Replace(want, "T#20s", "T#25s", 1) {
		t.Errorf("wash.st:\n%s", unifiedDiff("want", "got", want, got))
	}
}

// TestSiemensPullKeepsTheProject: only the project changed; and a CPU that
// runs what was deployed.
func TestSiemensPullKeepsTheProject(t *testing.T) {
	r := washRig(t, pullExports(t, "running"))
	before := dirSum(t, r.dir)
	if rep, _ := r.take(0); verdicts(rep.Items) != allSame {
		t.Fatalf("got %s", verdicts(rep.Items))
	}
	if dirSum(t, r.dir) != before {
		t.Error("a pull with nothing to take wrote something")
	}
	r.put("wash.st", strings.Replace(washST, "T#20s", "T#22s", 1))
	if rep, _ := r.take(0); verdicts(rep.Items) != only("naut_Wash", "KEPT") {
		t.Errorf("got %s", verdicts(rep.Items))
	}
	// A comment alone is no change of the program.
	r.put("wash.st", "(* a note *)\n\n"+washST)
	if rep, _ := r.take(0); verdicts(rep.Items) != allSame {
		t.Errorf("got %s", verdicts(rep.Items))
	}
}

// TestSiemensPullStops: what a pull does not take leaves every file as it
// was, also those it could have taken.
func TestSiemensPullStops(t *testing.T) {
	deployed, edited := pullExports(t, "deployed"), pullExports(t, "edited")
	for _, tc := range []struct {
		name  string
		cpu   map[string][]byte
		st    string // the project's, "" for the deployed one
		block string
		says  []string
	}{
		{"both sides", edited, strings.Replace(washST, "Step := 0;", "Step := 9;", 1), "naut_Wash", []string{"in the project since"}},
		{"a tag's start value", editExport(t, edited, "naut_Tags", "T#30S", "T#45S"), "", "naut_Tags", []string{"{name: WashTime, type: TIME, init: 45s}"}},
		{"the task's period", editExport(t, edited, "naut_OB_main", "<CyclicTime>100000<", "<CyclicTime>200000<"), "", "naut_OB_main", []string{"does not say", "CyclicTime"}},
		{"a block that is gone", without(edited, "naut_Wash_DB"), "", "naut_Wash_DB", []string{"gone from the CPU"}},
		{"a block that is new", with(edited, "naut_Extra", bytes.ReplaceAll(deployed["blocks/naut_Wash.xml"], []byte(">naut_Wash<"), []byte(">naut_Extra<"))), "", "naut_Extra", []string{"nothing that makes it"}},
		{"a ladder", with(edited, "naut_Wash", ladder(edited["blocks/naut_Wash.xml"])), "", "naut_Wash", []string{"LAD"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := washRig(t, tc.cpu)
			if tc.st != "" {
				r.put("wash.st", tc.st)
			}
			before := dirSum(t, r.dir)
			rep, _ := r.take(exitPullStopped)
			it := item(t, rep.Items, tc.block)
			if it.Verdict != "STOPPED" || !rep.Stopped || rep.OK || len(rep.Files) > 0 {
				t.Errorf("%s: %+v", tc.block, rep)
			}
			for _, w := range tc.says {
				if !strings.Contains(strings.Join(it.Details, "\n"), w) {
					t.Errorf("no %q in %q", w, it.Details)
				}
			}
			for _, i := range rep.Items {
				if i.Verdict == "TAKEN" {
					t.Errorf("%s TAKEN in a pull that stopped", i.Name)
				}
			}
			if dirSum(t, r.dir) != before {
				t.Error("a stopped pull wrote something")
			}
		})
	}
}

func with(files map[string][]byte, block string, xml []byte) map[string][]byte {
	out := without(files, block)
	out["blocks/"+block+".xml"] = xml
	return out
}

func without(files map[string][]byte, block string) map[string][]byte {
	out := map[string][]byte{}
	for k, v := range files {
		if k != "blocks/"+block+".xml" {
			out[k] = v
		}
	}
	return out
}

// TestSiemensPullDeployInDoubt: a load whose end nobody saw may have left an
// older program on the CPU. A pull would take the newest edits back out of
// the project, so it does not start; --check still runs.
func TestSiemensPullDeployInDoubt(t *testing.T) {
	r := washRig(t, pullExports(t, "edited"))
	r.doubt = true
	before := dirSum(t, r.dir)
	r.calls = nil
	_, errs, code := r.pull("--trust-certificate", pullPin)
	if code != 1 || !strings.Contains(errs, "in doubt") {
		t.Errorf("exit %d: %s", code, errs)
	}
	if len(r.calls) > 0 || dirSum(t, r.dir) != before {
		t.Errorf("it went on: %q", r.calls)
	}
	if out, errs, code := r.pull("--check", "--trust-certificate", pullPin); code != 0 {
		t.Errorf("--check: exit %d %s%s", code, out, errs)
	}
}

// TestSiemensPullFileChangedMeanwhile: a file saved in the editor while the
// pull ran is not overwritten.
func TestSiemensPullFileChangedMeanwhile(t *testing.T) {
	r := washRig(t, nil)
	p, err := siemensPullProject(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	had, err := readSiemensPulled(r.dir, "d-1")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planSiemensPull(p, pullExports(t, "deployed"), pullExports(t, "edited"), had)
	if err != nil || len(plan.files) != 1 {
		t.Fatalf("%v %+v", err, plan)
	}
	r.put("wash.st", washST+"\n")
	before := dirSum(t, r.dir)
	if err := plan.apply(r.dir, p.Files); err == nil || !strings.Contains(err.Error(), "wash.st changed") {
		t.Errorf("got %v", err)
	}
	if dirSum(t, r.dir) != before {
		t.Error("it wrote")
	}
	// A note that cannot be written puts the ST back.
	r.put("wash.st", washST)
	if err := os.Mkdir(filepath.Join(r.dir, siemensPulledName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := plan.apply(r.dir, p.Files); err == nil {
		t.Error("no error")
	}
	if r.file("wash.st") != washST {
		t.Error("the ST of a pull that failed stayed")
	}
}

// doubtful marks every deploy of a reply of the deploy record as one whose
// load nobody saw end.
func doubtful(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte(`"`+tiad.DeployLoaded+`"`), []byte(`"`+tiad.DeployInDoubt+`"`))
}

// TestSiemensPullNoteOfAnotherDeploy: after a new deploy the notes of a pull
// say nothing.
func TestSiemensPullNoteOfAnotherDeploy(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, siemensPulledName), []byte(`{"deploy":"d-1","blocks":{"naut_Wash":{"cpu":"a","project":"b"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for deploy, want := range map[string]int{"d-1": 1, "d-2": 0} {
		if r, err := readSiemensPulled(dir, deploy); err != nil || len(r.Blocks) != want || r.Deploy != deploy {
			t.Errorf("%s: %+v %v", deploy, r, err)
		}
	}
}

// plainCount is the recorded deploy with the count someone typed by hand:
// no comment, and code that does what ours does.
func plainCount(t *testing.T) map[string][]byte {
	t.Helper()
	out := pullExports(t, "edited")
	name := "blocks/naut_Wash.xml"
	out[name] = regexp.MustCompile(`(?s)<LineComment[^>]*>.*?</LineComment>|<Comment[^>]*UId[^>]*>.*?</Comment>`).ReplaceAll(out[name], nil)
	return out
}

// TestSiemensPullAgrees: both sides were given the same change. Nothing is
// to be taken, the forms that differ are named, and from here on a change of
// the project is the project's.
func TestSiemensPullAgrees(t *testing.T) {
	r := washRig(t, plainCount(t))
	same := strings.NewReplacer("T#8s", "T#10s", "END_IF;\nEND_PROGRAM", "END_IF;\nStep := Step;\nEND_PROGRAM").Replace(washST)
	r.put("wash.st", same)
	rep, _ := r.take(0)
	d := strings.Join(item(t, rep.Items, "naut_Wash").Details, "\n")
	if got := verdicts(rep.Items); got != allSame || r.file("wash.st") != same || len(rep.Files) > 0 {
		t.Fatalf("got %s %q\n%s", got, rep.Files, d)
	}
	for _, w := range []string{"64-bit wrap", "read from the timer itself"} {
		if !strings.Contains(d, w) {
			t.Errorf("no %q in\n%s", w, d)
		}
	}
	r.put("wash.st", washST)
	rep, _ = r.take(0)
	if got := verdicts(rep.Items); got != only("naut_Wash", "KEPT") || r.file("wash.st") != washST {
		t.Errorf("the project put back: %s\n%s", got, r.file("wash.st"))
	}
}

// TestSiemensPullCPUPutBack: a change that was pulled is undone on the CPU,
// so it is undone in the project.
func TestSiemensPullCPUPutBack(t *testing.T) {
	deployed := pullExports(t, "deployed")
	r := washRig(t, editExport(t, deployed, "naut_Wash", "T#20s", "T#25s"))
	if rep, _ := r.take(0); verdicts(rep.Items) != only("naut_Wash", "TAKEN") {
		t.Fatalf("got %s", verdicts(rep.Items))
	}
	r.fake.SetExportXML(deployed, pullExports(t, "running"))
	rep, _ := r.take(0)
	if got := verdicts(rep.Items); got != only("naut_Wash", "TAKEN") || r.file("wash.st") != washST {
		t.Errorf("got %s %q", got, item(t, rep.Items, "naut_Wash").Details)
	}
	// Undone in the project instead: its own, and how to take it again.
	r.put("wash.st", strings.Replace(washST, "T#20s", "T#25s", 1))
	rep, _ = r.take(0)
	if d := strings.Join(item(t, rep.Items, "naut_Wash").Details, " "); verdicts(rep.Items) != only("naut_Wash", "KEPT") || !strings.Contains(d, siemensPulledName) {
		t.Errorf("got %s %s", verdicts(rep.Items), d)
	}
}

// TestSiemensPullAgreesButForComments: the same change on both sides, with
// comments on the CPU's: those are taken, and nothing is in the way.
func TestSiemensPullAgreesButForComments(t *testing.T) {
	r := washRig(t, pullExports(t, "edited"))
	r.put("wash.st", strings.NewReplacer("T#8s", "T#10s", "END_IF;\nEND_PROGRAM", "END_IF;\nStep := Step;\nEND_PROGRAM").Replace(washST))
	rep, _ := r.take(0)
	if got := verdicts(rep.Items); got != only("naut_Wash", "TAKEN") {
		t.Fatalf("got %s %q", got, item(t, rep.Items, "naut_Wash").Details)
	}
	want := strings.NewReplacer(
		"T#8s", "T#10s",
		"IF washTimer.Q THEN\n", "// count direct from the timer\nIF washTimer.Q THEN\n",
		"END_IF;\nEND_PROGRAM", "END_IF;\n(* hand-typed check *)\nStep := Step;\nEND_PROGRAM",
	).Replace(washST)
	if got := r.file("wash.st"); got != want {
		t.Errorf("wash.st:\n%s", unifiedDiff("want", "got", want, got))
	}
}
