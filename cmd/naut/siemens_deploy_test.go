package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/siemens/tiad"
	"github.com/joyautomation/nautilus/siemens/tiad/tiadtest"
	swriter "github.com/joyautomation/nautilus/siemens/writer"
)

// The CPU of the deploy tests: a documentation address (RFC 5737).
const deployCPU = "192.0.2.10"

const siemensDeployManifest = `name: s7 demo
tasks:
  - program: main.st
    scan: SCAN
tags:
  - {name: Level, role: input, type: REAL}
target:
  siemens:
    station:
      cpu: {name: PLC_1, order: 6ES7 510-1DK03-0AB0, firmware: V3.1, address: 192.0.2.10, subnet-mask: 255.255.255.0, profinet-name: plc-1}
`

// The program: line 4 is the statement a test's compile error is on.
const siemensDeployProgram = "PROGRAM main\nVAR x : REAL; n : DINT; END_VAR\nn := n + 1;\nx := Level;\nEND_PROGRAM\n"

// deployRig is a project on disk and a fake tiad serving it.
type deployRig struct {
	t      *testing.T
	dir    string
	fake   *tiadtest.Fake // nil on another agent (tiad-fake)
	url    string
	token  string
	commit string
	// mangleDownload replaces a real download's reply with an unreadable
	// one, after the fake handled it.
	mangleDownload bool
	// base is how many downloads came before the test's own (cpuRuns).
	base int
	// failCompleteRecord fails the PUT of an adoption record that says the
	// adopt completed, as if naut died right after the agent's adopt.
	failCompleteRecord bool
	// oldSoftware answers a software import that carries prunePrefix as
	// an agent older than D1b does: 400, unknown field.
	oldSoftware bool
	// oldTypes answers a software import with a data type source as an
	// agent before D1b's types does (TypesRefused).
	oldTypes bool
	// oldResetData answers a download that carries resetData as an agent
	// before #1341 does: 400, unknown field.
	oldResetData bool
	// oldLayout answers the data layout check as an agent before #1341's
	// layout gate does: no such call.
	oldLayout bool
	// noResetData leaves --reset-data off a download (run adds it).
	noResetData bool
	// oldCompare answers a compare that asks for the adopt baseline as an
	// agent before #1347 does: 400, unknown field.
	oldCompare bool
}

// downloads are the downloads since the CPU ran its own project (cpuRuns).
func (r *deployRig) downloads() []tiadtest.Download {
	return r.fake.Downloads()[r.base:]
}

// station is the rig's station spec, as a deploy sends it.
func (r *deployRig) station() tiad.Station {
	r.t.Helper()
	m, err := project.ReadManifest(os.DirFS(r.dir), "")
	if err != nil {
		r.t.Fatal(err)
	}
	st, _, err := siemensStation(r.dir, m.Target.Siemens.Station)
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

// cpuRuns makes the CPU run a project of its own, as a CPU nautilus finds
// does: another engineering station's, built with the rig's station
// (password protection, the Full access user), loaded hardware and
// software, with a deploy record. It returns the path of that project's
// archive, as the customer's TIA project archive: archived after the load
// (what the CPU runs), or with stale before it.
func (r *deployRig) cpuRuns(stale bool) string {
	r.t.Helper()
	return r.cpuRunsAt(deployCPU, stale)
}

// cpuRunsAt is cpuRuns for the CPU at address (in the agent's targets).
func (r *deployRig) cpuRunsAt(address string, stale bool) string {
	r.t.Helper()
	c := tiad.New(r.url, r.token)
	ctx := context.Background()
	sec := tiad.Secrets{ConfigurationPassword: r.env()["NAUTILUS_SIEMENS_CONFIG_PASSWORD"], FullAccessPassword: tiadtest.BenchFullAccessPassword}
	st := r.station()
	st.CPU.Address = address
	s, err := c.CreateProject(ctx, "customer", st, sec)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := s.Compile(ctx, true, true); err != nil {
		r.t.Fatal(err)
	}
	var archive string
	if stale {
		if archive, err = s.Save(ctx, true); err != nil {
			r.t.Fatal(err)
		}
	}
	dl := tiadtest.AcceptHardware(tiad.DownloadRequest{Address: address, Hardware: true, Software: true, Announced: true, Secrets: &sec,
		Decisions: tiad.Decisions{StopCPU: tiad.Yes(), ResetData: tiad.Yes(), StartAfter: tiad.Yes(), UserManagementResetToProject: tiad.Yes(), Overwrite: tiad.Yes()}})
	dl.Attestation.CPUAccessControl = tiad.AttestCPUAccessDisabled
	if res, err := s.Download(ctx, dl); err != nil || !res.CompareEqual {
		r.t.Fatalf("the CPU's own project did not load: %+v %v", res, err)
	}
	if !stale {
		if archive, err = s.Save(ctx, true); err != nil {
			r.t.Fatal(err)
		}
	}
	b, err := c.GetFile(ctx, archive)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := s.Close(ctx); err != nil {
		r.t.Fatal(err)
	}
	f := filepath.Join(r.t.TempDir(), "Customer Line 3.zap21")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		r.t.Fatal(err)
	}
	if r.fake != nil {
		r.base = len(r.fake.Downloads())
	}
	return f
}

// adopt makes the CPU run its own project and adopts its archive with a
// build-only deploy, as the first step on a CPU nautilus finds running.
func (r *deployRig) adopt() {
	r.t.Helper()
	f := r.cpuRuns(false)
	if out, code := r.run("", false, "--adopt", f); code != 0 || !strings.Contains(out, "adopted the project archive Customer Line 3.zap21") {
		r.t.Fatalf("adopt: exit %d:\n%s", code, out)
	}
}

func newDeployRig(t *testing.T) *deployRig {
	t.Helper()
	r := &deployRig{t: t, dir: t.TempDir(), fake: tiadtest.New()}
	r.fake.Targets = []string{deployCPU}
	r.token = r.fake.Token
	// In front of the fake: a real download's reply can be replaced by
	// one the client cannot read (a proxy's 502 after the agent loaded).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		body, _ := io.ReadAll(q.Body)
		q.Body = io.NopCloser(bytes.NewReader(body))
		if r.failCompleteRecord && q.Method == http.MethodPut && strings.HasSuffix(q.URL.Path, "/adopted.json") && strings.Contains(string(body), `"complete":true`) {
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, "<html>gone</html>")
			return
		}
		if r.oldSoftware && strings.HasSuffix(q.URL.Path, "/software") && strings.Contains(string(body), `"prunePrefix"`) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"error":{"kind":"bad_request","message":"body: json: unknown field \"prunePrefix\"","fatal":false},"events":[]}`)
			return
		}
		if r.oldCompare && strings.HasSuffix(q.URL.Path, "/compare") && strings.Contains(string(body), `"layoutBaseline"`) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"error":{"kind":"bad_request","message":"body: unknown field \"layoutBaseline\"","fatal":false},"events":[]}`)
			return
		}
		if r.oldLayout && strings.HasSuffix(q.URL.Path, "/layout") {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"ok":false,"error":{"kind":"not_found","message":"no such call POST `+q.URL.Path+`","fatal":false},"events":[]}`)
			return
		}
		if r.oldResetData && strings.HasSuffix(q.URL.Path, "/download") && strings.Contains(string(body), `"resetData"`) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"error":{"kind":"bad_request","message":"body: unknown field \"decisions.resetData\"","fatal":false},"events":[]}`)
			return
		}
		if r.oldTypes && strings.HasSuffix(q.URL.Path, "/software") && strings.Contains(string(body), `.udt"`) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"error":{"kind":"bad_request","message":"src/naut_M.udt declares data type \"naut_M\": data types are not imported yet (TIA puts them beside the project's own, so tiad cannot keep a customer's apart). Nothing was imported","fatal":false},"events":[]}`)
			return
		}
		if r.mangleDownload && strings.HasSuffix(q.URL.Path, "/download") && !strings.Contains(string(body), `"dryRun":true`) {
			r.fake.ServeHTTP(httptest.NewRecorder(), q)
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, "<html>bad gateway</html>")
			return
		}
		r.fake.ServeHTTP(w, q)
	}))
	t.Cleanup(srv.Close)
	r.url = srv.URL
	r.write("100ms")
	return r
}

func (r *deployRig) write(scan string) {
	r.t.Helper()
	for name, body := range map[string]string{
		"nautilus.yaml": strings.Replace(siemensDeployManifest, "SCAN", scan, 1),
		"main.st":       siemensDeployProgram,
	} {
		if err := os.WriteFile(filepath.Join(r.dir, name), []byte(body), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
}

// run deploys with args (flags) and the operator's stdin; it returns
// stdout+stderr and the exit code.
func (r *deployRig) run(stdin string, terminal bool, args ...string) (string, int) {
	r.t.Helper()
	var out bytes.Buffer
	o := siemensDeployOptions{getenv: func(k string) string { return r.env()[k] },
		stdout: &out, stderr: &out, stdin: strings.NewReader(stdin), terminal: terminal, by: "test operator",
		gitCommit: func(string) string { return r.commit }, timeout: time.Minute}
	// Through the real flag parser, so a flag bound to the wrong field
	// fails here. A download names --start unless the test chose.
	if slices.Contains(args, "--download") && !slices.Contains(args, "--start") && !slices.Contains(args, "--no-start") {
		args = append(args, "--start")
	}
	// A download gets --reset-data (#1341), unless the test is of the
	// layout gate: an adopted CPU's first nautilus load needs it.
	if slices.Contains(args, "--download") && !slices.Contains(args, "--reset-data") && !r.noResetData {
		args = append(args, "--reset-data")
	}
	if err := parseSiemensDeployFlags(&o, append(append([]string{"--agent", r.url}, args...), r.dir), &out); err != nil {
		r.t.Fatalf("flags %v: %v\n%s", args, err, out.String())
	}
	code := siemensDeploy(context.Background(), o)
	return out.String(), code
}

// env is the deploy's environment: the agent's token and the station's
// secrets.
func (r *deployRig) env() map[string]string {
	return map[string]string{
		"NAUTILUS_TIAD_TOKEN":                   r.token,
		"NAUTILUS_SIEMENS_CONFIG_PASSWORD":      "Config-Pass-1234",
		"NAUTILUS_SIEMENS_FULL_ACCESS_PASSWORD": tiadtest.BenchFullAccessPassword,
	}
}

// generated is what the writer makes of the rig's project.
func (r *deployRig) generated() swriter.Output {
	r.t.Helper()
	in, err := siemensWriterInput(r.dir, "")
	if err != nil {
		r.t.Fatal(err)
	}
	out, diags, err := swriter.Write(in)
	if err != nil || len(diags) > 0 {
		r.t.Fatal(err, diags)
	}
	return out
}

// tiaBodyLine is the line TIA names for the first generated line of file
// holding want: 1 is BEGIN (TIA V21, #789).
func tiaBodyLine(t *testing.T, out swriter.Output, file, want string) string {
	t.Helper()
	for _, f := range out.Files {
		if f.Path != file {
			continue
		}
		begin := 0
		for i, l := range strings.Split(string(f.Data), "\n") {
			if l == "BEGIN" {
				begin = i + 1
			} else if begin > 0 && strings.Contains(l, want) {
				return strconv.Itoa(i + 1 - begin + 1)
			}
		}
	}
	t.Fatalf("%q not in the body of %s", want, file)
	return ""
}

// TestSiemensDeployMapsTIACompileErrorsToTheSourceLine: a compile error,
// as TIA V21 reports it (the body line in the leaf, the block in its
// parents), is printed against main.st's line, and nothing downloads.
func TestSiemensDeployMapsTIACompileErrorsToTheSourceLine(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	line := tiaBodyLine(t, r.generated(), "naut_main.scl", `#x := "naut_Tags".Level;`)
	r.fake.SetCompileResult(tiad.CompileResult{Result: "error", Errors: 1, Messages: []tiad.CompileMessage{
		{Object: line, Severity: "error", Text: "Tag \"naut_Tags\".Level not defined.", Path: []string{"PLC_1", "Program blocks", "nautilus", "naut_main (FB1)"}},
		{Object: "", Severity: "error", Text: "Compiling finished (errors: 1; warnings: 0)"},
	}})
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	want := filepath.Join(r.dir, "main.st") + ":4:1: error: TIA: Tag \"naut_Tags\".Level not defined. [naut_main]"
	if code != 1 || !strings.Contains(out, want) || !strings.Contains(out, "TIA's compile: 1 error(s), 0 warning(s); nothing downloaded") ||
		strings.Contains(out, "PLAN") {
		t.Fatalf("exit %d, want 1 with %q, stopping at the compile, in\n%s", code, want, out)
	}
	if len(r.downloads()) != 0 {
		t.Fatalf("a project that did not compile was downloaded: %+v", r.downloads())
	}
}

// TestSiemensDeployBuildsOnlyWithoutDownload: no flag compiles and stops,
// with nothing loaded and the project not saved.
func TestSiemensDeployBuildsOnlyWithoutDownload(t *testing.T) {
	r := newDeployRig(t)
	out, code := r.run("", false)
	if code != 0 || !strings.Contains(out, "built only") || !strings.Contains(out, "naut_OB_main: created") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if len(r.downloads()) != 0 {
		t.Fatal("build-only downloaded")
	}
	if _, ok := r.fake.File("projects/s7_demo/s7_demo.ap21"); !ok {
		t.Fatal("the project was not created")
	}
	// Not saved: the next run opens the project as it was created, with
	// none of the first run's blocks, so its OB is made again.
	out, _ = r.run("", false)
	if !strings.Contains(out, "naut_OB_main: created") {
		t.Fatalf("build-only saved the project:\n%s", out)
	}
}

// TestSiemensDeployAsksBeforeItLoads: the plan (OB steps, the dry run's
// question, every answer) is printed, and without a yes nothing loads.
func TestSiemensDeployAsksBeforeItLoads(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
	for _, c := range []struct {
		name, stdin string
		terminal    bool
		says        string
	}{
		{"no terminal, no --yes", "", false, "re-run with --yes"},
		{"answered no", "no\n", true, "not confirmed"},
		{"answered y", "y\n", true, "not confirmed"},
	} {
		out, code := r.run(c.stdin, c.terminal, "--download", "--dry-run", "--allow-stop", "--reset-data")
		if code != 1 || !strings.Contains(out, c.says) || strings.Contains(out, "TIA asks stop-cpu") {
			t.Fatalf("%s: exit %d:\n%s", c.name, code, out)
		}
		plan := out[strings.Index(out, "PLAN"):]
		for _, want := range []string{
			"the CPU still compares equal to it",
			"project: adopted from the project archive Customer Line 3.zap21 by test operator",
			"station: as adopted: the spec changes nothing in the adopted project's station, which is taken as the CPU's",
			"  hardware: not loaded\n",
			"cyclic interrupt OB naut_OB_main: created",
			"after your yes: a dry run first (--dry-run)",
			"announced: you have told everyone who shares this CPU",
			"user management: not answered",
			"stop the CPU if TIA needs to: yes (--allow-stop)",
			"reset the CPU's data: yes (--reset-data): ",
			"TIA's reinitialize check, which stops the CPU, is answered yes (--allow-stop)",
			"data layout: ",
			"start the CPU after the load: yes (--start), also a CPU that was in STOP before",
		} {
			if !strings.Contains(plan, want) {
				t.Errorf("%s: the plan lacks %q:\n%s", c.name, want, out)
			}
		}
		if len(r.downloads()) != 0 {
			t.Fatalf("%s: downloaded without a yes", c.name)
		}
	}
}

// TestSiemensDeployPlanListsForeignBlocks (#1326): the plan names every
// program block outside nautilus's group, which the download loads too,
// grouped and counted, the root first; whether they are on the CPU only
// when a compare in this deploy covered them; and an agent that does not
// report them says so, never an empty list.
func TestSiemensDeployPlanListsForeignBlocks(t *testing.T) {
	plan := func(r *deployRig) string {
		t.Helper()
		out, code := r.run("", false, "--download")
		if code != 1 || !strings.Contains(out, "PLAN") || len(r.downloads()) != 0 {
			t.Fatalf("exit %d, %d download(s):\n%s", code, len(r.downloads()), out)
		}
		return out[strings.Index(out, "PLAN"):]
	}
	r := newDeployRig(t)
	r.adopt()
	r.fake.OtherBlocks = []tiad.ForeignBlock{
		{Name: "probe_OB", Kind: "OB", Number: 35, Group: "probe"},
		{Name: "probe_FB", Kind: "FB", Number: 7, Group: "probe"},
		{Name: "probe_DB", Kind: "DB", Number: 8, Group: "probe"},
		{Name: "Pump", Kind: "FB", Number: 3, Group: "plant/pumps"},
		{Name: "naut_Inner", Kind: "FB", Number: 9, Group: "nautilus/inner"},
	}
	// The customer's data types (D1b) come after the blocks, by group.
	r.fake.SetTypes(tiadtest.TypesScript{Foreign: []tiadtest.ForeignType{{Name: "Recipe", Group: "plant"}, {Name: "Cust", Group: ""}, {Name: "Batch", Group: "plant"}}})
	p := plan(r)
	for _, want := range []string{
		"  also loads, not nautilus's: the program blocks' root (1 block: Main [OB1])\n" +
			"  also loads, not nautilus's: group plant/pumps (1 block: Pump [FB3])\n" +
			"  also loads, not nautilus's: group probe (3 blocks: probe_DB [DB8], probe_FB [FB7], probe_OB [OB35])\n" +
			"  also loads, not nautilus's: the PLC data types' root (1 data type: Cust)\n" +
			"  also loads, not nautilus's: data types group plant (2 data types: Batch, Recipe)\n" +
			"    on the CPU as they are: the adopted project compared equal with it before the import, which changes no block outside group nautilus\n",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the plan lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "naut_Inner") {
		t.Errorf("a block in a user group under nautilus's is listed as not nautilus's:\n%s", p)
	}

	// No adopt compare in this deploy: the plan does not say where they are.
	r = newDeployRig(t)
	r.adopt()
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data"); code != 0 {
		t.Fatalf("first download: exit %d:\n%s", code, out)
	}
	r.base = len(r.fake.Downloads())
	p = plan(r)
	// The CPU compared equal to the last deploy: the plan says so beside
	// "not compared with this project", not that nothing compared them
	// (#1568).
	if !strings.Contains(p, "  also loads, not nautilus's: the program blocks' root (1 block: Main [OB1])\n    the CPU compared equal to the last deploy d-") ||
		!strings.Contains(p, "; these were not compared with this project before the download") ||
		strings.Contains(p, "not compared with the CPU before this download") {
		t.Errorf("a deploy after one the CPU still compares equal to:\n%s", p)
	}
	r.fake.OmitForeign = true
	p = plan(r)
	if !strings.Contains(p, "other program blocks: this agent does not report the blocks outside group nautilus, which the download loads too (an agent older than #1326)") ||
		strings.Contains(p, "also loads") {
		t.Errorf("an agent that reports no foreign list:\n%s", p)
	}
	r.fake.OmitForeign = false

	// Changed outside nautilus since: accepted, and then nothing compared
	// these blocks with the CPU.
	r.fake.LoadOutside(deployCPU)
	out, code := r.run("", false, "--download", "--accept-outside-changes")
	if code != 1 || !strings.Contains(out, "PLAN") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if p = out[strings.Index(out, "PLAN"):]; !strings.Contains(p, "  also loads, not nautilus's: the program blocks' root (1 block: Main [OB1])\n    not compared with the CPU before this download") {
		t.Errorf("a deploy after the CPU changed outside nautilus:\n%s", p)
	}
}

// TestSiemensDeployPrunesOnlyItsOwn (D1b): the deploy's prune carries the
// block prefix, so the agent refuses, naming it, when nautilus's group
// holds something without the prefix that the deploy would delete; an
// agent older than that refuses the field, and naut says to reinstall it.
func TestSiemensDeployPrunesOnlyItsOwn(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.fake.SetTypes(tiadtest.TypesScript{Foreign: []tiadtest.ForeignType{{Name: "Theirs", Group: "nautilus"}}})
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, `data type "Theirs" in data types group "nautilus": not named with the prefix "naut_"`) || len(r.downloads()) != 0 {
		t.Fatalf("a deploy over a customer's type in nautilus's group: exit %d, %d download(s):\n%s", code, len(r.downloads()), out)
	}

	r = newDeployRig(t)
	r.adopt()
	r.oldSoftware = true
	out, code = r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "the agent is older than this naut (it does not know prunePrefix") || !strings.Contains(out, "reinstall tiad") || len(r.downloads()) != 0 {
		t.Fatalf("an agent older than prunePrefix: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployDataTypes (#1301 D1b): a project with a STRUCT sends
// its PLC data type ahead of the blocks and loads; the type is no block,
// so naut's own check of the blocks the compare saw does not ask for it
// (the agent's compare gate requires it by name). An agent that does not
// import data types yet is told to be reinstalled.
func TestSiemensDeployDataTypes(t *testing.T) {
	prog := "TYPE M : STRUCT run : BOOL; speed : REAL := 50.0; END_STRUCT; END_TYPE\nPROGRAM main\nVAR m : M; END_VAR\nm.speed := Level;\nEND_PROGRAM\n"
	r := newDeployRig(t)
	if err := os.WriteFile(filepath.Join(r.dir, "main.st"), []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	r.adopt()
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 0 || len(r.downloads()) != 1 || strings.Contains(out, "VERIFY") {
		t.Fatalf("a deploy with a data type: exit %d, %d download(s):\n%s", code, len(r.downloads()), out)
	}
	if !strings.Contains(out, "naut_M [UDT]") {
		t.Errorf("the group's listing lacks the type:\n%s", out)
	}

	r = newDeployRig(t)
	if err := os.WriteFile(filepath.Join(r.dir, "main.st"), []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	r.adopt()
	r.oldTypes = true
	out, code = r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "or does not import PLC data types): reinstall tiad") || len(r.downloads()) != 0 {
		t.Fatalf("an agent before data types: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployRefusesAStopItWasNotAllowed: when the dry run shows TIA
// stops the CPU, a deploy without --allow-stop refuses before asking.
func TestSiemensDeployRefusesAStopItWasNotAllowed(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
	out, code := r.run("", false, "--download", "--dry-run", "--yes")
	if code != 1 || !strings.Contains(out, "the dry run says TIA stops the CPU to load this: pass --allow-stop") ||
		strings.Contains(out, "downloading to") {
		t.Fatalf("exit %d, downloads %d:\n%s", code, len(r.downloads()), out)
	}
	// --reinit is retired (#1341): --reset-data answers TIA's
	// reinitialize check, which names no data block.
	var flagOut bytes.Buffer
	o := siemensDeployOptions{}
	if err := parseSiemensDeployFlags(&o, []string{"--download", "--reinit=naut_Tags", r.dir}, &flagOut); err == nil || !strings.Contains(flagOut.String(), "flag provided but not defined: -reinit") {
		t.Fatalf("--reinit: %v\n%s", err, flagOut.String())
	}
}

// TestSiemensDeployEndToEnd: one command loads, the record and the saved
// project follow; a second deploy with a new scan opens that project,
// shows the OB recreated with its old and new cycle before it asks, and
// checks the CPU still runs the first deploy.
func TestSiemensDeployEndToEnd(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
	r.commit = strings.Repeat("ab", 20)
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{"opened projects/s7_demo/s7_demo.ap21, adopted from the project archive Customer Line 3.zap21 (no download took it yet)",
		"station: no change", "comparing the adopted project with the CPU before anything is imported", "equal: the adopted project is what the CPU runs",
		"  hardware: not loaded\n", "downloaded; the online compare right after is equal",
		"deploy record d-", "source " + r.commit + " sha256:", "saved projects/s7_demo/s7_demo.ap21"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	dl := r.downloads()
	if len(dl) != 1 || dl[0].Request.Hardware || !dl[0].Request.Software || !dl[0].Request.Announced || dl[0].Request.OutsideChanges != nil ||
		dl[0].Request.Decisions.StopCPU == nil || !*dl[0].Request.Decisions.StopCPU ||
		dl[0].Request.Decisions.ConsistentDownload == nil || !*dl[0].Request.Decisions.ConsistentDownload {
		t.Fatalf("downloads: %+v", dl)
	}

	r.write("50ms")
	out, code = r.run("", false, "--download", "--allow-stop", "--reset-data")
	if code != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	plan := out[strings.Index(out, "PLAN"):]
	for _, want := range []string{"the CPU still compares equal to it", "naut_OB_main: RECREATED, was", "100 ms", "50 ms",
		"project: adopted from the project archive Customer Line 3.zap21", "station: as adopted", "  hardware: not loaded\n"} {
		if !strings.Contains(plan, want) {
			t.Errorf("the plan lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "opened projects/s7_demo/s7_demo.ap21 as last saved") || strings.Contains(out, "comparing the adopted project") {
		t.Fatalf("the second deploy did not open the saved project:\n%s", out)
	}
	if len(r.downloads()) != 1 {
		t.Fatal("downloaded without a yes")
	}
	out, code = r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 0 || len(r.downloads()) != 2 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployRefusesACPUChangedOutside: the CPU no longer runs its
// last deploy, so a deploy would replace someone's change; refused
// without --accept-outside-changes, which the plan then names.
func TestSiemensDeployRefusesACPUChangedOutside(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	r.fake.LoadOutside(deployCPU)
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "compares DIFFERENT") || !strings.Contains(out, "--accept-outside-changes") || len(r.downloads()) != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	out, code = r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--accept-outside-changes")
	if code != 0 || !strings.Contains(out, "replacing it anyway (--accept-outside-changes): the deploy record journals your accept, by test operator") ||
		len(r.downloads()) != 2 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	// The accept is on the record, naming the deploy whose verify found
	// the change.
	list, err := tiad.New(r.url, r.fake.Token).Deploys(context.Background(), deployCPU)
	if err != nil || len(list.Deploys) != 3 {
		t.Fatalf("%+v %v", list, err)
	}
	want := tiad.OutsideChangesRecord{By: "test operator", Verdict: tiad.OutsideDifferent, Deploy: list.Deploys[1].ID, ClaimedBy: "caller"}
	if oc := list.Deploys[0].OutsideChanges; oc == nil || *oc != want || list.Deploys[1].OutsideChanges != nil ||
		!strings.Contains(out, "outside change replaced, accepted by test operator (verdict different, deploy "+want.Deploy+")") {
		t.Fatalf("the record's accept: %+v, want %+v\n%s", list.Deploys[0].OutsideChanges, want, out)
	}
}

// TestSiemensDeployPinsTheCertificateForItsVerify (#2177): a deploy over
// an existing record verifies first, and that compare goes online before
// the download does; --trust-certificate pins the CPU's certificate for
// both, and a deploy without it pins none.
func TestSiemensDeployPinsTheCertificateForItsVerify(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data"); code != 0 {
		t.Fatalf("the first deploy: exit %d:\n%s", code, out)
	}
	const pin = "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"
	// TIA asks nothing: the project holds the CPU's certificate.
	r.fake.SetCertificate(tiadtest.CertificateScript{Project: pin})
	base, downloads := len(r.fake.Verifies()), len(r.downloads())
	// A pin that is not a SHA-256 is refused before anything runs (#2177
	// review B1).
	for _, bad := range []string{"AB:12:not a fingerprint", "sha256:" + pin, pin[:63], pin + "0", "garbage"} {
		out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--trust-certificate", bad)
		if code != 2 || !strings.Contains(out, "--trust-certificate") || !strings.Contains(out, tiad.NotACertificatePin) {
			t.Errorf("--trust-certificate %q: exit %d:\n%s", bad, code, out)
		}
	}
	if len(r.fake.Verifies()) != base || len(r.downloads()) != downloads {
		t.Fatalf("a bad pin reached the agent: %d verifies, %d downloads", len(r.fake.Verifies())-base, len(r.downloads())-downloads)
	}
	// The colon-separated form openssl prints is the same pin, sent in
	// its normal form.
	var colons []string
	for i := 0; i < len(pin); i += 2 {
		colons = append(colons, strings.ToUpper(pin[i:i+2]))
	}
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--trust-certificate", strings.Join(colons, ":")); code != 0 || strings.Count(out, "which is exactly the pinned "+pin) != 2 {
		t.Fatalf("the pinned deploy: exit %d, want the verify's and the download's certificate line:\n%s", code, out)
	}
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data"); code != 0 {
		t.Fatalf("the third deploy: exit %d:\n%s", code, out)
	}
	v := r.fake.Verifies()[base:]
	if len(v) != 2 || v[0].TrustCertificate != pin || v[1].TrustCertificate != "" {
		t.Fatalf("verify requests: %+v, want the pinned deploy's only to carry the pin", v)
	}
	if d := r.downloads(); len(d) != 3 || d[1].Request.Decisions.TrustCertificate != pin {
		t.Fatalf("downloads: %+v", d)
	}
}

// TestSiemensDeployRefusesAPinComparedWithNothing (#2218): the bench's
// stale --trust-certificate. The verify refuses it before anything is
// imported or loaded, and so does the download when no verify runs first;
// naut says what to do, and does it: the CPU's own pin, or none, deploys.
func TestSiemensDeployRefusesAPinComparedWithNothing(t *testing.T) {
	const (
		cpu   = "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"
		stale = "aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55"
	)
	r := newDeployRig(t)
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
	r.fake.SetCertificate(tiadtest.CertificateScript{Project: cpu})
	hw := []string{"--hardware", "--attest-hardware=as intended", "--cpu-access-control=disabled"}
	deploy := func(args ...string) (string, int) {
		return r.run("", false, append([]string{"--download", "--yes", "--allow-stop", "--reset-data"}, args...)...)
	}
	refused := func(what, out string, code int, says ...string) {
		t.Helper()
		for _, s := range append(says, "compared with nothing", "holds the certificate SHA-256 "+cpu, "or without --trust-certificate") {
			if code != 1 || !strings.Contains(out, s) {
				t.Fatalf("%s: exit %d, want 1 and %q:\n%s", what, code, s, out)
			}
		}
		if strings.Contains(out, "CPU certificate: compared") || strings.Contains(out, "is exactly the pinned") {
			t.Fatalf("%s claims the pin was compared:\n%s", what, out)
		}
	}
	// No deploy record: no verify, so the download itself refuses.
	out, code := deploy(append(hw, "--trust-certificate", stale)...)
	refused("the first deploy", out, code, "refused; nothing was loaded")
	if n := len(r.downloads()); n != 0 {
		t.Fatalf("%d loads", n)
	}
	if out, code := deploy(hw...); code != 0 || strings.Contains(out, "CPU certificate:") {
		t.Fatalf("without a pin: exit %d:\n%s", code, out)
	}
	out, code = deploy("--trust-certificate", stale)
	refused("the second deploy", out, code, "verify of the last deploy")
	if n := len(r.downloads()); n != 1 {
		t.Fatalf("%d loads, want the one without a pin", n)
	}
	if out, code := deploy("--trust-certificate", cpu); code != 0 {
		t.Fatalf("the CPU's own pin: exit %d:\n%s", code, out)
	}
}

// TestSiemensPinNeedsAnAgentThatComparesIt (#2218): an agent older than
// that takes any pin silently, so naut sends it none.
func TestSiemensPinNeedsAnAgentThatComparesIt(t *testing.T) {
	const pin = "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"
	r := newDeployRig(t)
	r.deployed()
	r.fake.SetCertificate(tiadtest.CertificateScript{Project: pin})
	r.fake.OldCertificateCheck = true
	verifies, loads := len(r.fake.Verifies()), len(r.downloads())
	out, code := r.run("", false, "--download", "--yes", "--trust-certificate", pin)
	if code != 1 || !strings.Contains(out, oldCertificateMessage) || len(r.fake.Verifies()) != verifies || len(r.downloads()) != loads {
		t.Fatalf("deploy: exit %d:\n%s", code, out)
	}
	r.fake.UI = true
	out, code = r.show("--online", "--trust-certificate", pin, "naut_main")
	if code != 1 || !strings.Contains(out, oldCertificateMessage) || len(r.fake.OnlineEvents()) != 0 {
		t.Fatalf("show: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployOutcomeUnknownComparesOnTheSession: a load whose
// compare is not equal ends in doubt; the deploy compares again on the
// same session and says what TIA may have done, never "done".
func TestSiemensDeployOutcomeUnknownComparesOnTheSession(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data"); code != 0 {
		t.Fatalf("the first deploy: exit %d:\n%s", code, out)
	}
	r.fake.CompareResult = &tiad.CompareResult{Equal: false, Differences: []tiad.Difference{{Object: "naut_main [FB1]", State: "different"}}}
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "OUTCOME UNKNOWN") || !strings.Contains(out, "the compare after it is DIFFERENT: naut_main [FB1] (different)") ||
		strings.Contains(out, "saved projects/") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// TestSiemensDeploySecretsAreNamedByVariable: a missing secret is refused
// naming the variable to set, before anything reaches the agent.
func TestSiemensDeploySecretsAreNamedByVariable(t *testing.T) {
	st := tiad.Station{CPU: tiad.CPU{ConfigurationProtection: tiad.ProtectPassword, AccessControl: tiad.AccessFullAccessUser},
		WebServer: &tiad.WebServer{Enabled: true, Users: []tiad.WebUser{{Name: "naut", Rights: []string{"read"}}, {Name: "ops-1", Rights: []string{"read"}}}}}
	_, err := siemensDeploySecrets(st, "naut", func(string) string { return "" })
	for _, want := range []string{"NAUTILUS_SIEMENS_CONFIG_PASSWORD", "NAUTILUS_SIEMENS_FULL_ACCESS_PASSWORD",
		"web user naut has no password: set NAUTILUS_SIEMENS_PASSWORD", "web user ops-1 has no password: set NAUTILUS_SIEMENS_WEB_PASSWORD_OPS_1"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
	env := map[string]string{"NAUTILUS_SIEMENS_CONFIG_PASSWORD": "Config-Pass-1234", "NAUTILUS_SIEMENS_FULL_ACCESS_PASSWORD": "Full-Access-5678",
		"NAUTILUS_SIEMENS_PASSWORD": "Web-Naut-Pass-9", "NAUTILUS_SIEMENS_WEB_PASSWORD_OPS_1": "Web-Ops-Pass-10"}
	sec, err := siemensDeploySecrets(st, "naut", func(k string) string { return env[k] })
	if err != nil || sec.WebUsers["naut"] != "Web-Naut-Pass-9" || sec.WebUsers["ops-1"] != "Web-Ops-Pass-10" || sec.FullAccessPassword != "Full-Access-5678" {
		t.Fatalf("%+v %v", sec, err)
	}
}

// TestSiemensDeployStopsWhenTheDryRunLoaded: the dry run comes only after
// the operator's yes, and one TIA ran without a check to cancel at may
// have loaded the CPU (siemens-ide.md §3.5): the deploy compares on the
// session, says so and goes no further, with no real download.
func TestSiemensDeployStopsWhenTheDryRunLoaded(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	out, code := r.run("yes\n", true, "--download", "--dry-run", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "dry run: OUTCOME UNKNOWN") || strings.Index(out, "Type yes") > strings.Index(out, "dry run: OUTCOME") ||
		strings.Contains(out, "downloading to") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployAnswersOnlyWhatItWasAllowed: without --allow-stop the
// download says no to a stop, so a check the dry run could not show is
// refused by TIA's answer, not given.
func TestSiemensDeployAnswersOnlyWhatItWasAllowed(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionAlarmTexts, Message: "load the alarm texts"}})
	out, code := r.run("", false, "--download", "--yes", "--no-start")
	if code != 0 || !strings.Contains(out, "stop the CPU: no. If TIA asks, the download is cancelled there and loads nothing") ||
		!strings.Contains(out, "start the CPU after the load: no, it stays in STOP (--no-start)") ||
		!strings.Contains(out, "no dry run (--dry-run asks") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	dl := r.downloads()
	if len(dl) != 1 {
		t.Fatalf("downloads: %+v", dl)
	}
	d := dl[0].Request.Decisions
	if d.StopCPU == nil || *d.StopCPU || d.StartAfter == nil || *d.StartAfter ||
		d.AcceptUnverifiedHardware != nil || d.UserManagementResetToProject != nil || d.Overwrite != nil {
		t.Fatalf("decisions: %+v", d)
	}
}

// TestSiemensDeployInDoubtAfterAStop: a check the answers do not cover,
// asked after the stop they allowed, cancels the download in doubt; the
// deploy says TIA may have stopped the CPU and never says done.
func TestSiemensDeployInDoubtAfterAStop(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"},
		{ID: tiad.QuestionUserManagement, Message: "user management"}})
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "download: OUTCOME UNKNOWN") || !strings.Contains(out, "TIA may already have acted on: stop-cpu") ||
		strings.Contains(out, "saved projects/") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployLoadsHardwareOnlyAttested: --hardware loads the
// hardware configuration with the operator's attestation and says it is
// unverified; a user-management reset is answered only with the observed
// access control.
func TestSiemensDeployLoadsHardwareOnlyAttested(t *testing.T) {
	r := newDeployRig(t)
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--hardware",
		"--attest-hardware=the CPU's hardware is what I intend to load", "--cpu-access-control=disabled")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{"hardware: LOADED (--hardware), unverified",
		`load the HARDWARE configuration, UNVERIFIED (tiad cannot compare hardware online), replacing the CPU's system data; attested by test operator: "the CPU's hardware is what I intend to load"`,
		"user management: RESET the CPU's to the project's (deletes the CPU's users), resting on your observation that its access control is disabled now",
		"WARNING: the hardware configuration was loaded UNVERIFIED"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if !strings.Contains(out, "station: a new TIA project, built from the spec") {
		t.Errorf("the plan does not say the project is new:\n%s", out)
	}
	dl := r.downloads()
	if len(dl) != 1 {
		t.Fatalf("downloads: %+v", dl)
	}
	q := dl[0].Request
	if !q.Hardware || q.Attestation == nil || q.Attestation.By != "test operator" || q.Attestation.Text != "the CPU's hardware is what I intend to load" ||
		q.Attestation.CPUAccessControl != "disabled" || q.Decisions.AcceptUnverifiedHardware == nil || !*q.Decisions.AcceptUnverifiedHardware ||
		q.Decisions.Overwrite == nil || !*q.Decisions.Overwrite || q.Decisions.UserManagementResetToProject == nil || !*q.Decisions.UserManagementResetToProject {
		t.Fatalf("request: %+v", q)
	}
}

// TestSiemensDeployTurnsAccessControlOnOnlyAsked: an adopted CPU whose
// access control is off is never turned on from the default
// access-control (full-access-user): the refusal names
// --turn-on-access-control. With it, a build says what it turned on and
// saves nothing, and a download prints it in the PLAN and loads it by a
// hardware load that resets user management, attested disabled.
func TestSiemensDeployTurnsAccessControlOnOnlyAsked(t *testing.T) {
	r := newDeployRig(t)
	r.cpuRuns(false)
	r.setStation(", configuration-protection: keep")
	out, code := r.run("", false, "--adopt", "upload")
	if code != 1 || !strings.Contains(out, "naut: --turn-on-access-control") || !strings.Contains(out, "never from the spec's default") {
		t.Fatalf("the default over an adopted CPU without access control: exit %d:\n%s", code, out)
	}
	// Only with the Full access user.
	manifest := filepath.Join(r.dir, "nautilus.yaml")
	swap := func(from, to string) {
		t.Helper()
		m, err := os.ReadFile(manifest)
		if err != nil || !strings.Contains(string(m), from) {
			t.Fatalf("manifest: %v", err)
		}
		if err := os.WriteFile(manifest, []byte(strings.Replace(string(m), from, to, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	swap("configuration-protection: keep}", "configuration-protection: keep, access-control: keep}")
	out, code = r.run("", false, "--adopt", "upload", "--turn-on-access-control")
	if code != 1 || !strings.Contains(out, "--turn-on-access-control turns access control on with the user \"nautilus\": it needs target.siemens.station.cpu.access-control full-access-user") {
		t.Fatalf("the flag with access-control keep: exit %d:\n%s", code, out)
	}
	swap("configuration-protection: keep, access-control: keep}", "configuration-protection: keep}")
	out, code = r.run("", false, "--adopt", "upload", "--turn-on-access-control")
	if code != 0 || !strings.Contains(out, "station note: "+tiadtest.TurnedOnNote) || !strings.Contains(out, "station note: the project's anonymous user is not active") {
		t.Fatalf("a build that turns it on: exit %d:\n%s", code, out)
	}
	hw := []string{"--download", "--yes", "--allow-stop", "--reset-data", "--hardware", "--attest-hardware=as intended", "--cpu-access-control=disabled"}
	// The download without the flag: the adopted project as found, with
	// the default spec, is refused again.
	out, code = r.run("", false, hw...)
	if code != 1 || !strings.Contains(out, "naut: --turn-on-access-control") || len(r.downloads()) != 0 {
		t.Fatalf("a download without the flag: exit %d:\n%s", code, out)
	}
	out, code = r.run("", false, append(hw, "--turn-on-access-control")...)
	if code != 0 {
		t.Fatalf("the turn-on download: exit %d:\n%s", code, out)
	}
	for _, want := range []string{"  access control: " + tiadtest.TurnedOnNote, "  access control: the project's anonymous user is not active",
		`  access control: the project holds no local user besides "nautilus"`,
		"user management: RESET the CPU's to the project's (deletes the CPU's users), resting on your observation that its access control is disabled now"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	dl := r.downloads()
	if len(dl) != 1 || !dl[0].Request.Hardware || dl[0].Request.Attestation == nil || dl[0].Request.Attestation.CPUAccessControl != tiad.AttestCPUAccessDisabled {
		t.Fatalf("downloads: %+v", dl)
	}
}

// TestSiemensDeployFlagsGoTogether: an acting flag without --download, a
// hardware load without the operator's statement, and an access control
// that is not one of the two words are refused before anything is read.
func TestSiemensDeployFlagsGoTogether(t *testing.T) {
	dl := func(o siemensDeployOptions) siemensDeployOptions {
		o.download, o.start, o.resetData = true, true, true
		return o
	}
	for i, c := range []struct {
		o    siemensDeployOptions
		says string
	}{
		{siemensDeployOptions{yes: true}, "go with --download"},
		{siemensDeployOptions{dryRun: true}, "go with --download"},
		{siemensDeployOptions{allowStop: true}, "go with --download"},
		{siemensDeployOptions{resetData: true}, "go with --download"},
		{siemensDeployOptions{start: true}, "go with --download"},
		{siemensDeployOptions{download: true, start: true, allowStop: true}, "--allow-stop needs --reset-data"},
		{siemensDeployOptions{acceptOutside: true}, "go with --download"},
		{siemensDeployOptions{download: true}, "--download needs --start or --no-start"},
		{siemensDeployOptions{download: true, start: true, noStart: true}, "--download needs --start or --no-start"},
		{dl(siemensDeployOptions{attest: "x"}), "go with --hardware"},
		{dl(siemensDeployOptions{cpuAccess: "disabled"}), "go with --hardware"},
		{dl(siemensDeployOptions{hardware: true}), "--hardware needs --attest-hardware"},
		{dl(siemensDeployOptions{hardware: true, attest: "  "}), "--hardware needs --attest-hardware"},
		{dl(siemensDeployOptions{hardware: true, attest: "x", cpuAccess: "off", by: "op"}), `--cpu-access-control "off"`},
		{dl(siemensDeployOptions{hardware: true, attest: strings.Repeat("x", tiad.MaxAttestationText+1), by: "op"}), "over 2000"},
		{dl(siemensDeployOptions{acceptOutside: true, by: " "}), "the operator's name"},
		{dl(siemensDeployOptions{hardware: true, attest: "x"}), "the operator's name"},
		{siemensDeployOptions{adopt: "project.ap21"}, `--adopt "project.ap21": want a project archive (.zap21), last-deploy or upload`},
		{siemensDeployOptions{adopt: "latest"}, "want a project archive"},
		{siemensDeployOptions{trustUnverified: true}, "--trust-unverified-certificate goes with --adopt upload"},
		{dl(siemensDeployOptions{adopt: "upload", trustUnverified: true, trustCertificate: strings.Repeat("ab", 32)}), "exclude each other"},
		{siemensDeployOptions{adopt: "x.zap21", trustUnverified: true}, "--trust-unverified-certificate goes with --adopt upload"},
		{dl(siemensDeployOptions{turnOnAccess: true}), "--turn-on-access-control with --download needs --hardware and --cpu-access-control disabled"},
		{dl(siemensDeployOptions{turnOnAccess: true, dryRun: true, hardware: true, attest: "x", cpuAccess: "disabled", by: "op"}), "--turn-on-access-control goes without --dry-run"},
		{dl(siemensDeployOptions{turnOnAccess: true, hardware: true, attest: "x", by: "op"}), "--turn-on-access-control with --download needs"},
		{dl(siemensDeployOptions{turnOnAccess: true, hardware: true, attest: "x", cpuAccess: "enabled", by: "op"}), "--turn-on-access-control with --download needs"},
	} {
		if err := c.o.flagsError(); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("case %d: %v, want %q", i, err, c.says)
		}
	}
	for i, o := range []siemensDeployOptions{{}, dl(siemensDeployOptions{yes: true, dryRun: true, allowStop: true, resetData: true}),
		{download: true, noStart: true, resetData: true}, dl(siemensDeployOptions{hardware: true, attest: "x", cpuAccess: "enabled", by: "op"}),
		dl(siemensDeployOptions{acceptOutside: true, by: "op"}), {adopt: "Line 3.ZAP21"}, {adopt: "upload", trustUnverified: true},
		dl(siemensDeployOptions{adopt: "last-deploy"}), {turnOnAccess: true}, {adopt: "upload", turnOnAccess: true},
		dl(siemensDeployOptions{turnOnAccess: true, hardware: true, attest: "x", cpuAccess: "disabled", by: "op"})} {
		if err := o.flagsError(); err != nil {
			t.Errorf("ok case %d: %v", i, err)
		}
	}
}

// TestSiemensDeployLayoutGate (#1341): the agent's data layout check
// decides whether a download needs --reset-data. Without a baseline
// (adopted, or a new layout) the deploy is refused before the plan,
// naming why, the changes and the data blocks, and printing the command
// to rerun without --yes; with the consent the whole program loads. Once
// the CPU verifiably holds a nautilus load, an unchanged layout loads
// without the consent, only what changed, and the plan says the CPU keeps
// its data; a layout change is refused, naming the data block it
// reaches. --allow-stop needs --reset-data. An agent without the layout
// check, or without the consent, is told to be reinstalled.
func TestSiemensDeployLayoutGate(t *testing.T) {
	var out bytes.Buffer
	o := siemensDeployOptions{by: "op"}
	if err := parseSiemensDeployFlags(&o, []string{"--agent", "http://h:8190", "--download", "--yes", "--start", "--attest-hardware", "it's the bench", "--hardware", "proj dir"}, &out); err != nil {
		t.Fatal(err)
	}
	if got := o.rerunWithResetData(); got != "naut siemens deploy --agent http://h:8190 --download --reset-data --start --attest-hardware 'it'\\''s the bench' --hardware 'proj dir'" {
		t.Errorf("rerun: %s", got)
	}
	// A flag's value spelt --yes stays its value (Fable).
	o2 := siemensDeployOptions{by: "op"}
	if err := parseSiemensDeployFlags(&o2, []string{"--download", "--hardware", "--attest-hardware", "--yes", "--start", "dir"}, &out); err != nil {
		t.Fatal(err)
	}
	if got := o2.rerunWithResetData(); got != "naut siemens deploy --download --reset-data --hardware --attest-hardware --yes --start dir" {
		t.Errorf("rerun keeps a value spelt --yes: %s", got)
	}
	if err := parseSiemensDeployFlags(&o2, []string{"--download", "--yes=true", "--start", "dir"}, &out); err != nil {
		t.Fatal(err)
	}
	if got := o2.rerunWithResetData(); got != "naut siemens deploy --download --reset-data --start dir" {
		t.Errorf("rerun drops --yes=true: %s", got)
	}
	if err := (siemensDeployOptions{download: true, start: true, allowStop: true}).flagsError(); err == nil ||
		!strings.Contains(err.Error(), "--allow-stop needs --reset-data: a load may return data blocks to their start values, retained ones included") {
		t.Fatalf("--allow-stop without --reset-data: %v", err)
	}
	if err := (siemensDeployOptions{download: true, start: true}).flagsError(); err != nil {
		t.Fatalf("a download without --reset-data passes the flags (the layout check decides): %v", err)
	}

	r := newDeployRig(t)
	r.adopt()
	// A journal line the agent cannot read may be a newer load: no
	// baseline, not even the adopted project's (#1347), so the consent and
	// the whole program. (The adopted project's own baseline is
	// TestSiemensDeployKeepsABrownfieldCPUsData.)
	r.fake.SetUnreadableLines(1)
	r.noResetData = true
	got, code := r.run("", false, "--download", "--yes")
	if code != 1 || len(r.downloads()) != 0 || strings.Contains(got, "PLAN") ||
		!strings.Contains(got, "this download needs --reset-data: no layout baseline (the adopt compare took no baseline: the deploy journal holds 1 line(s) the agent cannot read") ||
		!strings.Contains(got, "data layout baseline: none (the deploy journal holds 1 line(s)") ||
		!strings.Contains(got, "data blocks whose values may be lost: every one") || !strings.Contains(got, "Nothing was loaded. To accept the reset, and the stop TIA needs") ||
		!strings.Contains(got, "--download --reset-data --allow-stop --start") || strings.Contains(got, "--yes --") {
		t.Fatalf("a new layout without --reset-data: exit %d, %d download(s):\n%s", code, len(r.downloads()), got)
	}
	got, code = r.run("", false, "--download", "--yes", "--reset-data")
	r.fake.SetUnreadableLines(0)
	dls := r.fake.Downloads()
	if code != 0 || len(dls) != r.base+1 || dls[r.base].Request.Decisions.ResetData == nil || !*dls[r.base].Request.Decisions.ResetData ||
		dls[r.base].Request.LayoutDigest == "" || !dls[r.base].EveryBlock ||
		!strings.Contains(got, "reset the CPU's data: yes (--reset-data): there is no layout baseline") ||
		!strings.Contains(got, "TIA's reinitialize check stops the CPU, so without --allow-stop it is not answered") || !strings.Contains(got, "data layout: ") {
		t.Fatalf("with --reset-data: exit %d:\n%s", code, got)
	}
	// The CPU now holds that load, and the deploy verifies it first.
	got, code = r.run("", false, "--download", "--yes")
	dls = r.fake.Downloads()
	if code != 0 || len(dls) != r.base+2 || dls[r.base+1].Request.Decisions.ResetData != nil || dls[r.base+1].EveryBlock ||
		dls[r.base+1].Request.LayoutDigest == "" ||
		!strings.Contains(got, "reset the CPU's data: no. The data layout is unchanged since deploy") ||
		!strings.Contains(got, "data layout: unchanged since deploy") ||
		!strings.Contains(got, "stop the CPU: no. If TIA asks, the download is cancelled there and loads nothing: a GATE MISS") ||
		!strings.Contains(got, "CPU mode: not read") {
		t.Fatalf("an unchanged layout: exit %d:\n%s", code, got)
	}
	// A program variable more: its FB and instance DB change.
	if err := os.WriteFile(filepath.Join(r.dir, "main.st"), []byte(strings.Replace(siemensDeployProgram, "n : DINT;", "n : DINT; m : INT;", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	got, code = r.run("", false, "--download", "--yes")
	if code != 1 || len(r.fake.Downloads()) != r.base+2 || !strings.Contains(got, "CHANGED naut_main [FB]") ||
		!strings.Contains(got, "data blocks whose values may be lost (reset, or removed by the load): naut_main_DB") {
		t.Fatalf("a layout change without --reset-data: exit %d:\n%s", code, got)
	}

	for _, args := range [][]string{{"--download", "--yes", "--reset-data", "--allow-stop"}, {"--download", "--yes", "--reset-data", "--dry-run"}} {
		r = newDeployRig(t)
		r.adopt()
		r.oldResetData = true
		got, code = r.run("", false, args...)
		// A dry run stops where the agent refused: never on to the download.
		if code != 1 || !strings.Contains(got, "it does not know resetData, the consent to a reset of the CPU's data, #1341): reinstall tiad") || len(r.downloads()) != 0 ||
			(slices.Contains(args, "--dry-run") && strings.Contains(got, "downloading to")) {
			t.Fatalf("an agent before #1341 %v: exit %d:\n%s", args, code, got)
		}
	}
	r = newDeployRig(t)
	r.adopt()
	r.oldLayout = true
	got, code = r.run("", false, "--download", "--yes", "--reset-data")
	if code != 1 || !strings.Contains(got, "it has no data layout check") || !strings.Contains(got, "reinstall tiad") || len(r.downloads()) != 0 {
		t.Fatalf("an agent without the layout check: exit %d:\n%s", code, got)
	}
}

// TestGitHeadNamesNoCommitForADirtyProject: the deploy record claims a
// commit only when the project's files are that commit.
func TestGitHeadNamesNoCommitForADirtyProject(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if gitHead(dir) != "" {
		t.Fatal("a directory outside git named a commit")
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "main.st"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "x")
	if c := gitHead(dir); len(c) != 40 {
		t.Fatalf("clean: %q", c)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.st"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := gitHead(dir); c != "" {
		t.Fatalf("dirty: %q", c)
	}
}

// TestSiemensDeployNeverDryRunsUnasked: without --dry-run nothing reaches
// the CPU before the confirmation. Here TIA asks no check, so a dry run
// would have loaded (and ended in doubt); the one download is the real one.
func TestSiemensDeployNeverDryRunsUnasked(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 0 || strings.Contains(out, "OUTCOME UNKNOWN") || !strings.Contains(out, "no dry run (--dry-run asks") || len(r.downloads()) != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployDownloadsOnATypedYes: the operator's typed yes is the
// confirmation, as --yes is.
func TestSiemensDeployDownloadsOnATypedYes(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	out, code := r.run("yes\n", true, "--download", "--allow-stop", "--reset-data")
	if code != 0 || !strings.Contains(out, "Type yes") || len(r.downloads()) != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployInDoubtOnAnUnreadableReply: a download whose reply the
// client cannot read (a proxy's 502 after the agent loaded) is in doubt,
// never "nothing was loaded": the deploy compares on the session and
// saves nothing.
func TestSiemensDeployInDoubtOnAnUnreadableReply(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.mangleDownload = true
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "download: OUTCOME UNKNOWN") || strings.Contains(out, "nothing was loaded") ||
		!strings.Contains(out, "the compare after it is EQUAL") || strings.Contains(out, "saved projects/") || len(r.downloads()) != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployInDoubtComparesAPinnedCPU (#1325): the compare after
// a download in doubt is an online call to the pinned CPU too, and carries
// the operator's attestation, so it can still say what the CPU runs.
func TestSiemensDeployInDoubtComparesAPinnedCPU(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.fake.SetDevice(tiadtest.BenchDevice(), true)
	bench := tiadtest.BenchDevice()
	if _, err := tiad.New(r.url, r.token).SetPin(context.Background(), deployCPU, tiad.PinRequest{Device: &bench, Announced: true}); err != nil {
		t.Fatal(err)
	}
	r.mangleDownload = true
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--attest-order", "6ES7 510-1DK03-0AB0", "--attest-firmware", "3.1.3")
	if code != 1 || !strings.Contains(out, "download: OUTCOME UNKNOWN") || !strings.Contains(out, "the compare after it is EQUAL") || len(r.downloads()) != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployRefusesABrokenRecord: the last deploy's archive is not
// the one its record names, so nothing says what the CPU runs: refused
// without --accept-outside-changes.
func TestSiemensDeployRefusesABrokenRecord(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	r.write("50ms")
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	list, err := tiad.New(r.url, r.fake.Token).Deploys(context.Background(), deployCPU)
	if err != nil || len(list.Deploys) < 2 {
		t.Fatalf("%+v %v", list, err)
	}
	r.fake.SwapArchive(list.Deploys[0].Archive.File, list.Deploys[1].Archive.File)
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "its archive is broken") || !strings.Contains(out, "--accept-outside-changes") || len(r.downloads()) != 2 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	out, code = r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--accept-outside-changes")
	dl := r.downloads()
	if code != 0 || len(dl) != 3 || dl[2].Request.OutsideChanges == nil ||
		*dl[2].Request.OutsideChanges != (tiad.OutsideChanges{By: "test operator", Verdict: tiad.OutsideBroken, Deploy: list.Deploys[0].ID}) {
		t.Fatalf("exit %d, request %+v:\n%s", code, dl[len(dl)-1].Request.OutsideChanges, out)
	}
}

// TestSiemensDeployPrintsNoSecret: no password reaches the output, the
// station record or a source in the agent's work dir.
func TestSiemensDeployPrintsNoSecret(t *testing.T) {
	r := newDeployRig(t)
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--hardware", "--attest-hardware=as intended")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	raw, ok := r.fake.File(siemensStationRecord("s7_demo"))
	if !ok {
		t.Fatal("no station record")
	}
	for k, v := range r.env() {
		if k == "NAUTILUS_TIAD_TOKEN" {
			continue
		}
		if strings.Contains(out, v) || strings.Contains(string(raw), v) {
			t.Errorf("%s's value is in the output or the station record", k)
		}
		for _, f := range r.generated().Files {
			if b, _ := r.fake.File(siemensSourceDir + "/s7_demo/" + f.Path); strings.Contains(string(b), v) {
				t.Errorf("%s's value is in %s", k, f.Path)
			}
		}
	}
	if strings.Contains(out, r.fake.Token) {
		t.Error("the agent's token is in the output")
	}
}

// TestSiemensDeploySaysWhetherTheStationChanged: after a hardware load,
// the next plan says the spec is the one loaded, or that it changed and
// the hardware is not loaded unless asked.
func TestSiemensDeploySaysWhetherTheStationChanged(t *testing.T) {
	r := newDeployRig(t)
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--hardware", "--attest-hardware=as intended"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	out, code := r.run("", false, "--download", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "station: the spec is the one the last hardware load loaded") || !strings.Contains(out, "  hardware: not loaded\n") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	m, _ := os.ReadFile(filepath.Join(r.dir, "nautilus.yaml"))
	if err := os.WriteFile(filepath.Join(r.dir, "nautilus.yaml"), []byte(strings.Replace(string(m), "subnet-mask: 255.255.255.0", "subnet-mask: 255.255.255.0, router: 192.0.2.1", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code = r.run("", false, "--download", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "station: the spec CHANGED since the last hardware load") ||
		!strings.Contains(out, "hardware: NOT loaded, although it may differ from the CPU's (the station spec changed since the last hardware load)") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployAcceptsAnUnreadableJournalOnlyOnRecord: journal lines
// the agent cannot read may hide a newer deploy: refused without the
// accept, and the accept goes out as verdict unreadable, naming no deploy.
func TestSiemensDeployAcceptsAnUnreadableJournalOnlyOnRecord(t *testing.T) {
	r := newDeployRig(t)
	r.fake.SetUnreadableLines(1)
	hw := []string{"--hardware", "--attest-hardware=as intended", "--cpu-access-control=enabled"}
	out, code := r.run("", false, append([]string{"--download", "--yes", "--allow-stop", "--reset-data"}, hw...)...)
	if code != 1 || !strings.Contains(out, "1 journal line(s) the agent cannot read") || len(r.downloads()) != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	out, code = r.run("", false, append([]string{"--download", "--yes", "--allow-stop", "--reset-data", "--accept-outside-changes"}, hw...)...)
	dl := r.downloads()
	if code != 0 || len(dl) != 1 || dl[0].Request.OutsideChanges == nil ||
		*dl[0].Request.OutsideChanges != (tiad.OutsideChanges{By: "test operator", Verdict: tiad.OutsideUnreadable}) {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// setStation rewrites the manifest's cpu line with extra settings.
func (r *deployRig) setStation(extra string) {
	r.t.Helper()
	m, err := os.ReadFile(filepath.Join(r.dir, "nautilus.yaml"))
	if err != nil {
		r.t.Fatal(err)
	}
	b := strings.Replace(string(m), "profinet-name: plc-1}", "profinet-name: plc-1"+extra+"}", 1)
	if err := os.WriteFile(filepath.Join(r.dir, "nautilus.yaml"), []byte(b), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// adoption is the deploy's adoption record in the agent's work dir.
func (r *deployRig) adoption() *siemensAdoption {
	r.t.Helper()
	raw, ok := r.fake.File(siemensAdoptionRecord("s7_demo"))
	if !ok {
		return nil
	}
	var a siemensAdoption
	if err := json.Unmarshal(raw, &a); err != nil {
		r.t.Fatal(err)
	}
	return &a
}

// TestSiemensDeployAdoptsTheCPUsProject (#1272): a first deploy to a CPU
// that runs a project of its own, with that project's archive: adopted as
// the deploy's saved project, opened, the station unchanged, compared
// equal with the CPU before anything is imported, loaded software only,
// compared equal and saved; the next deploy builds on it, and a second
// --adopt is refused.
func TestSiemensDeployAdoptsTheCPUsProject(t *testing.T) {
	r := newDeployRig(t)
	f := r.cpuRuns(false)
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--adopt", f)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	order := []string{
		"adopted the project archive Customer Line 3.zap21 as projects/s7_demo/s7_demo.ap21",
		"its CPU: PLC_1 6ES7 510-1DK03-0AB0",
		"opened projects/s7_demo/s7_demo.ap21, adopted from the project archive Customer Line 3.zap21 (no download took it yet)",
		"comparing the adopted project with the CPU before anything is imported",
		"equal: the adopted project is what the CPU runs",
		"station: no change",
		"PLAN for the CPU at 192.0.2.10",
		"project: adopted from the project archive Customer Line 3.zap21 by test operator",
		"station: as adopted: the spec changes nothing in the adopted project's station, which is taken as the CPU's",
		"  hardware: not loaded\n",
		"downloaded; the online compare right after is equal",
		"saved projects/s7_demo/s7_demo.ap21 for the next deploy",
	}
	at := 0
	for _, want := range order {
		i := strings.Index(out[at:], want)
		if i < 0 {
			t.Fatalf("missing, or out of order, %q in\n%s", want, out)
		}
		at += i
	}
	if strings.Contains(out, "taken over") || strings.Contains(out, "may differ") {
		t.Fatalf("the plan doubts the adopted station:\n%s", out)
	}
	dl := r.downloads()
	if len(dl) != 1 || dl[0].Request.Hardware || !dl[0].Request.Software || dl[0].Request.Attestation != nil ||
		dl[0].Request.Decisions.UserManagementResetToProject != nil || dl[0].Request.OutsideChanges != nil {
		t.Fatalf("downloads: %+v", dl)
	}
	if a := r.adoption(); a == nil || !a.Downloaded || !a.Complete || a.Source != "archive" || a.Archive != "Customer Line 3.zap21" ||
		len(a.SHA256) != 64 || a.By != "test operator" || a.StationChanged {
		t.Fatalf("the adoption record: %+v", a)
	}
	if _, ok := r.fake.File(siemensSourceDir + "/s7_demo/adopt.zap21"); ok {
		t.Fatal("the archive's copy stayed in the agent's work dir")
	}

	// The next deploy builds on it: no compare before the import, the
	// plan still says where it came from.
	r.write("50ms")
	out, code = r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 0 || !strings.Contains(out, "opened projects/s7_demo/s7_demo.ap21 as last saved") || strings.Contains(out, "comparing the adopted project") ||
		!strings.Contains(out, "project: adopted from the project archive Customer Line 3.zap21") || !strings.Contains(out, "  hardware: not loaded\n") ||
		len(r.downloads()) != 2 {
		t.Fatalf("the second deploy: exit %d:\n%s", code, out)
	}
	// --adopt again, once a download took the adoption: refused.
	out, code = r.run("", false, "--adopt", f)
	if code != 1 || !strings.Contains(out, "tiad holds this deploy's saved project already") || !strings.Contains(out, "nothing was adopted") {
		t.Fatalf("--adopt over a downloaded adoption: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployKeepsABrownfieldCPUsData (#1347): the first deploy onto
// a CPU that runs a program nautilus never loaded, built on its adopted
// project, needs no --reset-data: the adopt compare took the project's
// data layout, nautilus only adds blocks, and the plan lists each one;
// only what changed loads. The next deploy builds on its own record.
func TestSiemensDeployKeepsABrownfieldCPUsData(t *testing.T) {
	r := newDeployRig(t)
	f := r.cpuRuns(false)
	r.noResetData = true
	out, code := r.run("", false, "--download", "--yes", "--adopt", f)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	order := []string{
		"comparing the adopted project with the CPU before anything is imported",
		"equal: the adopted project is what the CPU runs",
		"data layout baseline: the adopted project as the CPU runs it (",
		"PLAN for the CPU at 192.0.2.10",
		"data layout: unchanged since the adopted project (adopted:",
		"adds to the CPU: ",
		"nothing already on the CPU changes its data layout, so its data is kept",
		"reset the CPU's data: no. The data layout of everything already on the CPU is unchanged since the adopted project (adopted:",
		"downloaded; the online compare right after is equal",
	}
	at := 0
	for _, want := range order {
		i := strings.Index(out[at:], want)
		if i < 0 {
			t.Fatalf("missing, or out of order, %q in\n%s", want, out)
		}
		at += i
	}
	// Every block nautilus adds, by kind and name; the cyclic OB with
	// what the import made of it.
	adds := out[strings.Index(out, "adds to the CPU: "):]
	adds = adds[:strings.Index(adds, "\n")]
	for _, want := range []string{"OB naut_OB_main (", "cyclic interrupt", "FB naut_main", "DB naut_main_DB", "global DB naut_Tags"} {
		if !strings.Contains(adds, want) {
			t.Fatalf("the plan's adds line lacks %q: %s", want, adds)
		}
	}
	dl := r.downloads()
	if len(dl) != 1 || dl[0].EveryBlock || dl[0].Request.Decisions.ResetData != nil || dl[0].Request.LayoutDigest == "" {
		t.Fatalf("downloads: %+v", dl)
	}
	ds, err := tiad.New(r.url, r.token).Deploys(context.Background(), deployCPU)
	if err != nil || len(ds.Deploys) == 0 || !strings.HasPrefix(ds.Deploys[0].LayoutBaseline, tiad.AdoptBaselinePrefix) {
		t.Fatalf("the record names the adopt baseline: %+v %v", ds.Deploys, err)
	}
	// The next deploy: its own record is the baseline, no --reset-data.
	out, code = r.run("", false, "--download", "--yes")
	if code != 0 || strings.Contains(out, "comparing the adopted project") || !strings.Contains(out, "data layout: unchanged since deploy "+ds.Deploys[0].ID) {
		t.Fatalf("the next deploy: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployAdoptDryRunThenLoad (#1347, naut-lead): the everyday
// flows. --dry-run runs TIA's first check and then the load, in one
// deploy: the dry run, cancelled at that check, loads nothing and leaves
// the adopt baseline standing, so the load keeps the CPU's data without
// --reset-data. And a plan declined at the prompt, then the same command:
// the second run adopts and compares again, and keeps the data too.
func TestSiemensDeployAdoptDryRunThenLoad(t *testing.T) {
	r := newDeployRig(t)
	f := r.cpuRuns(false)
	r.noResetData = true
	// TIA asks its consistent-download check, at which a dry run cancels.
	r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionConsistentDownload, Message: "consistent download"}})
	out, code := r.run("no\n", true, "--download", "--dry-run", "--adopt", f)
	if code == 0 || !strings.Contains(out, "nothing already on the CPU changes its data layout, so its data is kept") || len(r.downloads()) != 0 {
		t.Fatalf("a declined plan: exit %d, %d download(s):\n%s", code, len(r.downloads()), out)
	}
	out, code = r.run("", false, "--download", "--yes", "--dry-run", "--adopt", f)
	if code != 0 || !strings.Contains(out, "data layout baseline: the adopted project as the CPU runs it (") ||
		!strings.Contains(out, "data layout: unchanged since the adopted project (adopted:") || !strings.Contains(out, "TIA asks consistent-download") ||
		!strings.Contains(out, "downloaded; the online compare right after is equal") {
		t.Fatalf("the dry run, then the load: exit %d:\n%s", code, out)
	}
	// The cancelled dry run loaded nothing; the one load took only what
	// changed, without the consent.
	dl := r.downloads()
	if len(dl) != 1 || dl[0].Request.DryRun || dl[0].EveryBlock || dl[0].Request.Decisions.ResetData != nil {
		t.Fatalf("downloads: %+v", dl)
	}
}

// TestSiemensDeployAdoptOnAnOldAgent: an agent before #1347 takes no adopt
// baseline: the deploy says reinstall, before anything is imported.
func TestSiemensDeployAdoptOnAnOldAgent(t *testing.T) {
	r := newDeployRig(t)
	f := r.cpuRuns(false)
	r.oldCompare = true
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--adopt", f)
	if code != 1 || !strings.Contains(out, oldAdoptBaselineMessage) || strings.Contains(out, "PLAN for") || len(r.downloads()) != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployRefusesAnAdoptedArchiveTheCPUDoesNotRun: an archive of
// another state than the CPU's is adopted, but the download refuses it
// before anything is imported; the adoption no download took is replaced
// by the next --adopt, here the CPU's last deploy.
func TestSiemensDeployRefusesAnAdoptedArchiveTheCPUDoesNotRun(t *testing.T) {
	r := newDeployRig(t)
	f := r.cpuRuns(true)
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--adopt", f)
	if code != 1 || !strings.Contains(out, "refusing the download: the adopted project (the project archive Customer Line 3.zap21) is not what the CPU runs") ||
		!strings.Contains(out, "nothing was imported or downloaded") || strings.Contains(out, "blocks in group") || len(r.downloads()) != 0 {
		t.Fatalf("a stale archive: exit %d:\n%s", code, out)
	}
	// Without --adopt, the next deploy compares it again: still refused.
	out, code = r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "is not what the CPU runs") || len(r.downloads()) != 0 {
		t.Fatalf("the stale adoption again: exit %d:\n%s", code, out)
	}
	out, code = r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--adopt", "last-deploy")
	if code != 0 || !strings.Contains(out, "replacing the adopted project (from the project archive Customer Line 3.zap21), which no download took yet") ||
		!strings.Contains(out, "adopted the archive of deploy d-") || !strings.Contains(out, "equal: the adopted project is what the CPU runs") ||
		len(r.downloads()) != 1 {
		t.Fatalf("--adopt last-deploy: exit %d:\n%s", code, out)
	}
	if a := r.adoption(); a == nil || a.Source != adoptLastDeploy || !strings.HasPrefix(a.Deploy, "d-") || !a.Downloaded {
		t.Fatalf("the adoption record: %+v", a)
	}
}

// TestSiemensDeployRefusesWhatANewProjectCannotDo: with no project of its
// own, a deploy refuses up front, naming --adopt: a software-only download
// of a new project, and keep in a new project, which would have nothing to
// keep. Nothing is created and nothing downloads.
func TestSiemensDeployRefusesWhatANewProjectCannotDo(t *testing.T) {
	r := newDeployRig(t)
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "refusing the download: this deploy would build a NEW TIA project from the station spec") ||
		!strings.Contains(out, "--adopt <its project archive .zap21>") || !strings.Contains(out, "--hardware --attest-hardware") {
		t.Fatalf("a new project, software only: exit %d:\n%s", code, out)
	}
	if _, ok := r.fake.File("projects/s7_demo/s7_demo.ap21"); ok || len(r.downloads()) != 0 {
		t.Fatal("a refused deploy created a project or downloaded")
	}
	for _, c := range []struct{ extra, says string }{
		{", access-control: keep", "cpu access-control: keep"},
		{", configuration-protection: keep", "cpu configuration-protection: keep"},
		{", access-control: keep, configuration-protection: keep", "cpu access-control, configuration-protection: keep"},
	} {
		r := newDeployRig(t)
		r.setStation(c.extra)
		for _, args := range [][]string{nil, {"--download", "--yes", "--allow-stop", "--reset-data"}} {
			out, code := r.run("", false, args...)
			if code != 1 || !strings.Contains(out, c.says) || !strings.Contains(out, "Adopt the CPU's project first: --adopt") {
				t.Fatalf("%q %v: exit %d:\n%s", c.extra, args, code, out)
			}
			if _, ok := r.fake.File("projects/s7_demo/s7_demo.ap21"); ok {
				t.Fatalf("%q: a project was created", c.extra)
			}
		}
	}
	// Build only, the new project is made, with the note.
	out, code = r.run("", false)
	if code != 0 || !strings.Contains(out, "note: a new project downloads only with --hardware") {
		t.Fatalf("build only: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployAdoptsAnUpload: --adopt upload reads the CPU into a
// project of the deploy's, which the download then builds on; the station
// as the upload brought it (keep, keep) changes nothing.
func TestSiemensDeployAdoptsAnUpload(t *testing.T) {
	// --trust-certificate reaches the upload, which then leaves no device
	// pin behind. (A stale one is refused by the verify before it.)
	t.Run("PinnedCertificate", func(t *testing.T) {
		cpu := strings.Repeat("ab", 32)
		r := newDeployRig(t)
		r.cpuRuns(false)
		r.setStation(", access-control: keep, configuration-protection: keep")
		r.fake.SetCertificate(tiadtest.CertificateScript{Presented: cpu})
		r.fake.SetQuestions([]tiad.Question{{ID: tiad.QuestionStopCPU, Message: "stop the CPU"}})
		out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--adopt", "upload", "--trust-certificate", cpu)
		if code != 0 || !strings.Contains(out, "(device pin: none)") || strings.Contains(out, "the agent pinned this CPU's identity") || len(r.downloads()) != 1 {
			t.Fatalf("the CPU's certificate: exit %d:\n%s", code, out)
		}
	})
	r := newDeployRig(t)
	r.cpuRuns(false)
	r.setStation(", access-control: keep, configuration-protection: keep")
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--adopt", "upload")
	if code != 0 || !strings.Contains(out, "uploading the CPU's program from 192.0.2.10 (read-only: it reaches the CPU)") ||
		!strings.Contains(out, "adopted an upload of the CPU as projects/s7_demo/s7_demo.ap21") || !strings.Contains(out, "station: no change") ||
		!strings.Contains(out, "equal: the adopted project is what the CPU runs") || !strings.Contains(out, "load the devices the project keeps as found: io-device-up") ||
		!strings.Contains(out, "user management: keep the CPU's users as they are") || len(r.downloads()) != 1 || r.downloads()[0].Request.Hardware {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if a := r.adoption(); a == nil || a.Source != adoptUpload || !a.Complete || !a.Downloaded {
		t.Fatalf("the adoption record: %+v", a)
	}
	// An upload's layout is no baseline yet (#1347, Fable): the first
	// download needed --reset-data and loaded the whole program.
	if !strings.Contains(out, "data layout baseline: none (an upload's layout is not taken as a baseline yet") || !strings.Contains(out, "data layout: no baseline") || !r.downloads()[0].EveryBlock {
		t.Fatalf("an upload's first download:\n%s", out)
	}
}

// TestSiemensDeployAfterAnAdoptedUploadOfAPinnedCPU (#1325): the upload
// of --adopt upload pins the CPU, and the agent cannot read a CPU's
// identity online, so the download after it is refused, naming the way
// on; with the operator's attestation of the order number and firmware it
// loads, and the deploy record keeps the attestation. An attestation that
// differs from the pin is refused as a changed device, and nothing loads.
func TestSiemensDeployAfterAnAdoptedUploadOfAPinnedCPU(t *testing.T) {
	for _, oneRun := range []bool{false, true} {
		t.Run(map[bool]string{false: "build then download", true: "one run"}[oneRun], func(t *testing.T) {
			r := newDeployRig(t)
			r.cpuRuns(false)
			r.setStation(", access-control: keep, configuration-protection: keep")
			r.fake.SetDevice(tiadtest.BenchDevice(), true)
			dl := []string{"--download", "--yes", "--allow-stop", "--reset-data"}
			if oneRun {
				dl = append(dl, "--adopt", "upload")
			} else {
				out, code := r.run("", false, "--adopt", "upload")
				if code != 0 || !strings.Contains(out, "(device pin: first-trust)") ||
					!strings.Contains(out, "while the agent cannot read a CPU's identity online (#789) that takes --attest-order and --attest-firmware, read off the CPU itself") {
					t.Fatalf("--adopt upload: exit %d:\n%s", code, out)
				}
			}
			out, code := r.run("", false, dl...)
			if code != 1 || !strings.Contains(out, "device_unverified") || !strings.Contains(out, "naut: --attest-order and --attest-firmware") ||
				!strings.Contains(out, "off the device itself") || len(r.downloads()) != 0 {
				t.Fatalf("download to the pinned CPU with no attestation: exit %d, %d download(s):\n%s", code, len(r.downloads()), out)
			}
			if oneRun {
				// The upload pinned the CPU; the next --adopt upload matches it.
				dl = append(dl[:4:4], "--adopt", "upload")
			}
			bad := append(append([]string{}, dl...), "--attest-order", "6ES7 510-1DK03-0AB0", "--attest-firmware", "V3.2.0")
			out, code = r.run("", false, bad...)
			if code != 1 || !strings.Contains(out, "device_changed") || !strings.Contains(out, `firmware "V3.1" is attested as "V3.2.0"`) || len(r.downloads()) != 0 {
				t.Fatalf("download attested as another firmware: exit %d, %d download(s):\n%s", code, len(r.downloads()), out)
			}
			good := append(append([]string{}, dl...), "--attest-order", "6ES7510-1DK03-0AB0", "--attest-firmware", "3.1.3")
			out, code = r.run("", false, good...)
			if code != 0 || len(r.downloads()) != 1 ||
				!strings.Contains(out, `device: you attest order "6ES7510-1DK03-0AB0", firmware "3.1.3", read off the CPU by test operator`) ||
				!strings.Contains(out, `device pin: checked against your attestation, not read online (#789): test operator read order "6ES7510-1DK03-0AB0", firmware "3.1.3" off the CPU; the pin holds order "6ES7 510-1DK03-0AB0", firmware "V3.1"`) {
				t.Fatalf("attested download: exit %d, %d download(s):\n%s", code, len(r.downloads()), out)
			}
			if a := r.downloads()[0].Request.DeviceAttestation; a == nil || a.By != "test operator" || a.Firmware != "3.1.3" {
				t.Fatalf("the download carried %+v", a)
			}
			l, err := tiad.New(r.url, r.token).Deploys(context.Background(), deployCPU)
			if err != nil || len(l.Deploys) == 0 || l.Deploys[0].DeviceAttestation == nil || l.Deploys[0].DeviceAttestation.Order != "6ES7510-1DK03-0AB0" {
				t.Fatalf("the deploy record does not keep the attestation: %+v %v", l.Deploys, err)
			}
			// The next deploy verifies the CPU against that record first: an
			// online call to the pinned CPU too.
			next := []string{"--download", "--yes", "--allow-stop", "--reset-data"}
			out, code = r.run("", false, next...)
			if code != 1 || !strings.Contains(out, "verify of the last deploy") || !strings.Contains(out, "device_unverified") || len(r.downloads()) != 1 {
				t.Fatalf("the next deploy with no attestation: exit %d, %d download(s):\n%s", code, len(r.downloads()), out)
			}
			out, code = r.run("", false, append(next, "--attest-order", "6ES7 510-1DK03-0AB0", "--attest-firmware", "V3.1.3")...)
			if code != 0 || len(r.downloads()) != 2 {
				t.Fatalf("the next deploy, attested: exit %d, %d download(s):\n%s", code, len(r.downloads()), out)
			}
		})
	}
}

// TestSiemensAttestFlags: --attest-order and --attest-firmware go
// together, and are checked before anything is read.
func TestSiemensAttestFlags(t *testing.T) {
	for _, x := range []struct {
		f    deviceAttestFlags
		by   string
		want string
	}{
		{deviceAttestFlags{order: "6ES7 510-1DK03-0AB0"}, "op", "--attest-order and --attest-firmware go together"},
		{deviceAttestFlags{firmware: "V3.1.3"}, "op", "--attest-order and --attest-firmware go together"},
		{deviceAttestFlags{order: "x", firmware: "V3.1"}, "", "must name who gives it"},
		{deviceAttestFlags{order: "x", firmware: "three"}, "op", `deviceAttestation.firmware "three" is not a firmware version`},
	} {
		if _, err := x.f.attestation(x.by); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%+v by %q: %v, want %q", x.f, x.by, err, x.want)
		}
		o := siemensDeployOptions{device: x.f, by: x.by}
		if err := o.flagsError(); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("deploy %+v by %q: %v, want %q", x.f, x.by, err, x.want)
		}
	}
	if a, err := (deviceAttestFlags{}).attestation("op"); a != nil || err != nil {
		t.Fatalf("no flags: %+v %v", a, err)
	}
	var out bytes.Buffer
	if err := parseSiemensShowFlags(&siemensShowOptions{}, []string{"--attest-order", "x", "--attest-firmware", "V3.1", "Main"}, &out); err == nil ||
		!strings.Contains(out.String(), "go with --online") {
		t.Fatalf("show without --online: %v %s", err, out.String())
	}
}

// TestSiemensDeployNeverBuildsOnAnUnfinishedAdopt: an upload that failed
// leaves a project the deploy never builds on until --adopt runs again.
func TestSiemensDeployNeverBuildsOnAnUnfinishedAdopt(t *testing.T) {
	r := newDeployRig(t)
	r.cpuRuns(false)
	r.setStation(", access-control: keep, configuration-protection: keep")
	// The upload goes through, but the CPU's identity cannot be read from
	// it: the agent fails it after the project was made.
	r.fake.SetDevice(tiad.DeviceIdentity{Order: "6ES7 510-1DK03-0AB0"}, false)
	out, code := r.run("", false, "--adopt", "upload")
	if code != 1 || !strings.Contains(out, "naut siemens deploy: upload: ") {
		t.Fatalf("a failing upload: exit %d:\n%s", code, out)
	}
	if a := r.adoption(); a == nil || a.Complete {
		t.Fatalf("the adoption record after a failed upload: %+v", a)
	}
	out, code = r.run("", false)
	if code != 1 || !strings.Contains(out, "the last --adopt (an upload of the CPU) did not finish") || strings.Contains(out, "compiled") {
		t.Fatalf("a deploy on an unfinished adopt: exit %d:\n%s", code, out)
	}
	r.fake.SetDevice(tiadtest.BenchDevice(), false)
	if out, code := r.run("", false, "--adopt", "upload"); code != 0 || !strings.Contains(out, "replacing the adopted project") {
		t.Fatalf("--adopt again: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployRefusesWhenTheCPUsLastDeployIsAnotherProject: the CPU's
// last deploy loaded another project (a restore, another deploy), so this
// deploy's saved project is not what it runs: refused as a change outside
// it, and journalled when accepted.
func TestSiemensDeployRefusesWhenTheCPUsLastDeployIsAnotherProject(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	r.cpuRuns(false)
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "loaded another project (projects/customer/customer.ap21), not this deploy's saved one (projects/s7_demo/s7_demo.ap21)") ||
		!strings.Contains(out, "--accept-outside-changes") || len(r.downloads()) != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	list, err := tiad.New(r.url, r.fake.Token).Deploys(context.Background(), deployCPU)
	if err != nil {
		t.Fatal(err)
	}
	out, code = r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--accept-outside-changes")
	dl := r.downloads()
	if code != 0 || len(dl) != 1 || dl[0].Request.OutsideChanges == nil ||
		*dl[0].Request.OutsideChanges != (tiad.OutsideChanges{By: "test operator", Verdict: tiad.OutsideOtherProject, Deploy: list.Deploys[0].ID}) ||
		!strings.Contains(out, "verdict other-project") {
		t.Fatalf("exit %d, request %+v:\n%s", code, dl, out)
	}
}

// TestSiemensDeployBuildsKeepWithoutPasswords: an adopted keep/keep
// station uses neither the configuration password nor the Full access
// user's, so a build-only deploy needs neither.
func TestSiemensDeployBuildsKeepWithoutPasswords(t *testing.T) {
	r := newDeployRig(t)
	f := r.cpuRuns(false)
	r.setStation(", access-control: keep, configuration-protection: keep")
	var out bytes.Buffer
	o := siemensDeployOptions{getenv: func(k string) string {
		if k == "NAUTILUS_TIAD_TOKEN" {
			return r.fake.Token
		}
		return ""
	}, stdout: &out, stderr: &out, stdin: strings.NewReader(""), by: "test operator", gitCommit: func(string) string { return "" }, timeout: time.Minute}
	if err := parseSiemensDeployFlags(&o, []string{"--agent", r.url, "--adopt", f, r.dir}, &out); err != nil {
		t.Fatal(err)
	}
	if code := siemensDeploy(context.Background(), o); code != 0 || !strings.Contains(out.String(), "station: no change") || !strings.Contains(out.String(), "built only") {
		t.Fatalf("exit %d:\n%s", code, out.String())
	}
}

// TestSiemensDeployAdoptsLastDeployOnlyWhatTheCPURuns: --adopt last-deploy
// takes the record's archive only while the CPU compares equal to it.
func TestSiemensDeployAdoptsLastDeployOnlyWhatTheCPURuns(t *testing.T) {
	r := newDeployRig(t)
	r.cpuRuns(false)
	r.fake.LoadOutside(deployCPU)
	// Refused as an adopt, never pointed at --accept-outside-changes, which
	// would not make that archive what the CPU runs.
	for _, args := range [][]string{{}, {"--accept-outside-changes"}} {
		out, code := r.run("", false, append([]string{"--download", "--yes", "--allow-stop", "--reset-data", "--adopt", "last-deploy"}, args...)...)
		if code != 1 || !strings.Contains(out, "--adopt last-deploy: last deploy") || !strings.Contains(out, "compares DIFFERENT") ||
			!strings.Contains(out, "so that archive is not what the CPU runs") || len(r.downloads()) != 0 {
			t.Fatalf("%v: exit %d:\n%s", args, code, out)
		}
	}
	if _, ok := r.fake.File("projects/s7_demo/s7_demo.ap21"); ok {
		t.Fatal("a refused adopt left a project")
	}
	// And no record at all: nothing to adopt, with or without --download.
	r = newDeployRig(t)
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--adopt", "last-deploy")
	if code != 1 || !strings.Contains(out, "--adopt last-deploy: no deploy record for this CPU") || !strings.Contains(out, "so there is no archive to adopt") {
		t.Fatalf("no record, --download: exit %d:\n%s", code, out)
	}
	out, code = r.run("", false, "--adopt", "last-deploy")
	if code != 1 || !strings.Contains(out, "--adopt last-deploy: no deploy record for the CPU at 192.0.2.10") {
		t.Fatalf("no record: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeploySaysAnAdoptedStationChanged: once a software-only
// download took a station change, the CPU's own station is not the
// project's any more: the plan says the hardware may differ from then on.
func TestSiemensDeploySaysAnAdoptedStationChanged(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	r.setStation(", router: 192.0.2.1")
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 0 || !strings.Contains(out, `station: cpu PLC_1 router none -> "192.0.2.1"`) ||
		!strings.Contains(out, "station: this deploy CHANGES the project's station (above)") ||
		!strings.Contains(out, "hardware: NOT loaded, although it may differ from the CPU's (this deploy changes the project's station)") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if a := r.adoption(); a == nil || !a.StationChanged {
		t.Fatalf("the adoption record: %+v", a)
	}
	out, code = r.run("", false, "--download", "--allow-stop", "--reset-data")
	if code != 1 || strings.Contains(out, "station: as adopted") || !strings.Contains(out, "hardware: NOT loaded, although it may differ from the CPU's") {
		t.Fatalf("the next plan: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployNeverAdoptsAnotherCPUsProject: two like CPUs; the
// archive of the one at .11, adopted for the deploy of the one at .10, is
// refused when adopted (its CPU is elsewhere), and nothing is placed or
// downloaded. An adopted project the compare says is at another address
// is refused before anything is imported.
func TestSiemensDeployNeverAdoptsAnotherCPUsProject(t *testing.T) {
	const other = "192.0.2.11"
	r := newDeployRig(t)
	r.fake.Targets = append(r.fake.Targets, other)
	r.cpuRuns(false)
	f := r.cpuRunsAt(other, false)
	for _, args := range [][]string{nil, {"--download", "--yes", "--allow-stop", "--reset-data"}} {
		out, code := r.run("", false, append(args, "--adopt", f)...)
		if code != 1 || !strings.Contains(out, "has its CPU at 192.0.2.11, not at 192.0.2.10, the deploy's CPU") || len(r.downloads()) != 0 {
			t.Fatalf("%v: exit %d:\n%s", args, code, out)
		}
		if _, ok := r.fake.File("projects/s7_demo/s7_demo.ap21"); ok {
			t.Fatalf("%v: a refused adopt left a project", args)
		}
	}
	// The compare's own address is checked too.
	r = newDeployRig(t)
	r.adopt()
	r.fake.CompareResult = &tiad.CompareResult{Equal: true, Differences: []tiad.Difference{}, Address: other}
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, `has its CPU at "192.0.2.11", not at 192.0.2.10, the deploy's CPU`) || strings.Contains(out, "blocks in group") || len(r.downloads()) != 0 {
		t.Fatalf("a compare with another CPU: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployNeverBuildsOnAnAdoptItCouldNotRecord: naut fails right
// after the agent placed the adopted project (the record of it never
// says complete): no deploy builds on that project until --adopt again.
func TestSiemensDeployNeverBuildsOnAnAdoptItCouldNotRecord(t *testing.T) {
	r := newDeployRig(t)
	f := r.cpuRuns(false)
	r.failCompleteRecord = true
	if out, code := r.run("", false, "--adopt", f); code != 1 {
		t.Fatalf("the adopt whose record failed: exit %d:\n%s", code, out)
	}
	if _, ok := r.fake.File("projects/s7_demo/s7_demo.ap21"); !ok {
		t.Fatal("the agent's adopt did not place the project")
	}
	r.failCompleteRecord = false
	out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data")
	if code != 1 || !strings.Contains(out, "the last --adopt (the project archive Customer Line 3.zap21) did not finish") || len(r.downloads()) != 0 {
		t.Fatalf("a deploy on the unrecorded adopt: exit %d:\n%s", code, out)
	}
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--adopt", f); code != 0 || len(r.downloads()) != 1 {
		t.Fatalf("--adopt again: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployAdoptForgetsAnOldHardwareLoad: the station record of a
// hardware load of an earlier project says nothing of an adopted one.
func TestSiemensDeployAdoptForgetsAnOldHardwareLoad(t *testing.T) {
	r := newDeployRig(t)
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data", "--hardware", "--attest-hardware=as intended", "--cpu-access-control=enabled"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if err := tiad.New(r.url, r.token).DeleteFile(context.Background(), "projects/s7_demo/s7_demo.ap21"); err != nil {
		t.Fatal(err)
	}
	f := r.cpuRuns(false)
	out, code := r.run("", false, "--download", "--allow-stop", "--reset-data", "--adopt", f)
	if code != 1 || strings.Contains(out, "the spec is the one the last hardware load loaded") || !strings.Contains(out, "station: as adopted") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if _, ok := r.fake.File(siemensStationRecord("s7_demo")); ok {
		t.Fatal("the old station record survived the adopt")
	}
}

// TestSiemensDeployAdoptedProjectIsItsCPUs: once a download took the
// adopted project of the CPU at .10, a copy of the nautilus project for a
// like CPU at .11, its name unchanged, is refused: it would build on the
// other CPU's project, its blocks and all.
func TestSiemensDeployAdoptedProjectIsItsCPUs(t *testing.T) {
	r := newDeployRig(t)
	r.fake.Targets = append(r.fake.Targets, "192.0.2.11")
	r.adopt()
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	m, _ := os.ReadFile(filepath.Join(r.dir, "nautilus.yaml"))
	if err := os.WriteFile(filepath.Join(r.dir, "nautilus.yaml"), []byte(strings.Replace(string(m), "address: 192.0.2.10", "address: 192.0.2.11", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"--download", "--yes", "--allow-stop", "--reset-data"}} {
		out, code := r.run("", false, args...)
		if code != 1 || !strings.Contains(out, "was adopted from the CPU at 192.0.2.10, and target.siemens.station.cpu.address is 192.0.2.11") || len(r.downloads()) != 1 {
			t.Fatalf("%v: exit %d:\n%s", args, code, out)
		}
	}
}

// TestSiemensDeployRefusesAnUploadWithoutItsCPU: an upload whose CPU the
// agent could not read adopts nothing a deploy builds on.
func TestSiemensDeployRefusesAnUploadWithoutItsCPU(t *testing.T) {
	r := newDeployRig(t)
	r.cpuRuns(false)
	r.setStation(", access-control: keep, configuration-protection: keep")
	r.fake.UploadCPUError = "the project holds two CPUs"
	out, code := r.run("", false, "--adopt", "upload")
	if code != 1 || !strings.Contains(out, "the adopted project's CPU could not be read") || !strings.Contains(out, "the project holds two CPUs") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if a := r.adoption(); a == nil || a.Complete {
		t.Fatalf("the adoption record: %+v", a)
	}
}

// TestSiemensDeployAdoptTypoKeepsTheAdoption: an --adopt that fails its own
// checks (no such file, no record) leaves an earlier adoption as it was.
func TestSiemensDeployAdoptTypoKeepsTheAdoption(t *testing.T) {
	r := newDeployRig(t)
	r.adopt()
	if out, code := r.run("", false, "--adopt", filepath.Join(r.dir, "no-such.zap21")); code != 2 || !strings.Contains(out, "--adopt: open") {
		t.Fatalf("a missing archive: exit %d:\n%s", code, out)
	}
	if a := r.adoption(); a == nil || !a.Complete || a.Source != "archive" {
		t.Fatalf("the adoption record after a typo: %+v", a)
	}
	if out, code := r.run("", false, "--download", "--yes", "--allow-stop", "--reset-data"); code != 0 {
		t.Fatalf("the adoption still deploys: exit %d:\n%s", code, out)
	}
}

// TestSiemensDeployConsentOnlyFromTheFlag (#1341, Fable): the decisions
// carry resetData only when --reset-data was given, whatever else the
// options say, so no caller that skips flagsError can make consent.
func TestSiemensDeployConsentOnlyFromTheFlag(t *testing.T) {
	for _, o := range []siemensDeployOptions{{download: true, allowStop: true, start: true}, {download: true, start: true}} {
		d := &siemensDeployer{o: o}
		if dec, _ := d.decisions(tiad.Station{}, nil); dec.ResetData != nil {
			t.Errorf("%+v: resetData %v without --reset-data", o, *dec.ResetData)
		}
		o.resetData = true
		d = &siemensDeployer{o: o}
		if dec, _ := d.decisions(tiad.Station{}, nil); dec.ResetData == nil || !*dec.ResetData {
			t.Errorf("%+v: no resetData with --reset-data", o)
		}
	}
}
