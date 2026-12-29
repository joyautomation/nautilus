package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/siemens/tiad"
	"github.com/joyautomation/nautilus/siemens/tiad/tiadtest"
)

// tarFiles reads the files of a .tar.gz, by path.
func tarFiles(t *testing.T, file string) map[string][]byte {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if out[h.Name], err = io.ReadAll(r); err != nil {
			t.Fatal(err)
		}
	}
}

// pullExports is one set of testdata/siemenspull, as an export of blocks
// writes it. They are TIA V21's own, from the bench S7-1500: "deployed" the
// project a deploy loaded, "running" an upload from the CPU while it ran
// that, "edited" an upload after a hand change to naut_Wash was loaded.
func pullExports(t *testing.T, set string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for p, data := range tarFiles(t, "testdata/siemenspull/tia-v21.tar.gz") {
		if path.Dir(p) == set {
			out["blocks/"+path.Base(p)] = data
		}
	}
	if len(out) != 5 {
		t.Fatalf("set %s: %d files", set, len(out))
	}
	return out
}

// editExport replaces old by new once in the named block's export.
func editExport(t *testing.T, files map[string][]byte, block, old, new string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for k, v := range files {
		out[k] = v
	}
	p := "blocks/" + block + ".xml"
	if n := bytes.Count(out[p], []byte(old)); n != 1 {
		t.Fatalf("%s holds %q %d times, want once", block, old, n)
	}
	out[p] = bytes.Replace(out[p], []byte(old), []byte(new), 1)
	return out
}

// ladder makes an export say its block is written in LAD, which the reader
// does not read.
func ladder(xml []byte) []byte {
	return bytes.ReplaceAll(xml, []byte("<ProgrammingLanguage>SCL<"), []byte("<ProgrammingLanguage>LAD<"))
}

func verdicts(items []pullItem) string {
	var s []string
	for _, i := range items {
		s = append(s, i.Name+" "+i.Verdict)
	}
	return strings.Join(s, ", ")
}

const allSame = "naut_OB_main SAME, naut_Tags SAME, naut_Wash SAME, naut_Wash_DB SAME"

func only(block, verdict string) string {
	return strings.Replace(allSame, block+" SAME", block+" "+verdict, 1)
}

func item(t *testing.T, items []pullItem, name string) pullItem {
	t.Helper()
	for _, i := range items {
		if i.Name == name {
			return i
		}
	}
	t.Fatalf("no item %s in %s", name, verdicts(items))
	return pullItem{}
}

// TestSiemensPullRunningCPUIsSame: an upload from the CPU while it runs what
// was deployed (its counters moving, another export time) is SAME on every
// block.
func TestSiemensPullRunningCPUIsSame(t *testing.T) {
	deployed, running := pullExports(t, "deployed"), pullExports(t, "running")
	if bytes.Equal(deployed["blocks/naut_Wash.xml"], running["blocks/naut_Wash.xml"]) {
		t.Fatal("the two exports are the same bytes: this shows nothing")
	}
	if got := verdicts(compareSiemensExports("naut_", deployed, running)); got != allSame {
		t.Fatalf("got %s", got)
	}
}

func TestSiemensPullHandEdit(t *testing.T) {
	items := compareSiemensExports("naut_", pullExports(t, "deployed"), pullExports(t, "edited"))
	if got := verdicts(items); got != only("naut_Wash", "CHANGED") {
		t.Fatalf("got %s", got)
	}
	d := strings.Join(item(t, items, "naut_Wash").Details, "\n")
	for _, want := range []string{"\n-", "\n+", "T#8S", "T#10S"} {
		if !strings.Contains(d, want) {
			t.Errorf("no %q in the line diff:\n%s", want, d)
		}
	}
}

// TestSiemensPullOneConstant: one constant changes that block alone, and
// the diff shows both lines.
func TestSiemensPullOneConstant(t *testing.T) {
	deployed := pullExports(t, "deployed")
	cpu := editExport(t, deployed, "naut_Wash", "T#20s", "T#25s")
	items := compareSiemensExports("naut_", deployed, cpu)
	if got := verdicts(items); got != only("naut_Wash", "CHANGED") {
		t.Fatalf("got %s", got)
	}
	var minus, plus []string
	for _, l := range item(t, items, "naut_Wash").Details {
		switch l[0] {
		case '-':
			minus = append(minus, l)
		case '+':
			plus = append(plus, l)
		}
	}
	if len(minus) != 1 || len(plus) != 1 || !strings.Contains(minus[0], "T#20S") || !strings.Contains(plus[0], "T#25S") {
		t.Fatalf("diff: - %q + %q", minus, plus)
	}
}

// TestSiemensPullCyclicPeriod: a cyclic OB's period and phase are in no
// SCL text and scl.Diff leaves them out.
func TestSiemensPullCyclicPeriod(t *testing.T) {
	deployed := pullExports(t, "deployed")
	for _, tc := range []struct{ name, old, new, want string }{
		{"period", "<CyclicTime>100000<", "<CyclicTime>200000<", "CyclicTime (microseconds): 200000, not 100000"},
		{"phase", "<PhaseOffset>0<", "<PhaseOffset>500<", "PhaseOffset: 500, not 0"},
		{"number", "<Number>30<", "<Number>31<", "Number: 31, not 30"},
	} {
		items := compareSiemensExports("naut_", deployed, editExport(t, deployed, "naut_OB_main", tc.old, tc.new))
		if got := verdicts(items); got != only("naut_OB_main", "CHANGED") {
			t.Fatalf("%s: got %s", tc.name, got)
		}
		if d := item(t, items, "naut_OB_main").Details; !slices.Equal(d, []string{tc.want}) {
			t.Errorf("%s: details %q", tc.name, d)
		}
	}
}

// TestSiemensPullAtan2Comment: TIA reads the writer's source as
// Windows-1252, so the ATAN2 helper's ± comes back as two characters. Both
// sides are TIA's export, so the untouched block is SAME; a comment someone
// did change is not.
func TestSiemensPullAtan2Comment(t *testing.T) {
	all := tarFiles(t, "../../siemens/scl/testdata/tia-v21.tar.gz")
	block := all["b2/naut_ATAN2.xml"]
	if !bytes.Contains(block, []byte("Â±")) {
		t.Fatal("the captured export holds no garbled comment: this shows nothing")
	}
	deployed := map[string][]byte{"blocks/naut_ATAN2.xml": block}
	later := map[string][]byte{"blocks/naut_ATAN2.xml": exportStamp.ReplaceAll(block, []byte("<Created>2027-01-01T00:00:00Z</Created>"))}
	if got := verdicts(compareSiemensExports("naut_", deployed, later)); got != "naut_ATAN2 SAME" {
		t.Fatalf("untouched: %s", got)
	}
	changed := map[string][]byte{"blocks/naut_ATAN2.xml": bytes.Replace(block, []byte("Â±"), []byte("+-"), 1)}
	if got := verdicts(compareSiemensExports("naut_", deployed, changed)); got != "naut_ATAN2 CHANGED" {
		t.Fatalf("a changed comment: %s", got)
	}
}

// TestSiemensPullNewGoneForeignAndUnread: what is only on one side, a block
// without the prefix, and a block the reader cannot read.
func TestSiemensPullNewGoneForeignAndUnread(t *testing.T) {
	deployed := pullExports(t, "deployed")
	cpu := pullExports(t, "deployed")
	cpu["blocks/naut_Extra.xml"] = bytes.ReplaceAll(cpu["blocks/naut_Wash.xml"], []byte("<Name>naut_Wash</Name>"), []byte("<Name>naut_Extra</Name>"))
	delete(cpu, "blocks/naut_Tags.xml")
	cpu["blocks/Main.xml"] = append(slices.Clone(cpu["blocks/Main.xml"]), ' ')
	cpu["blocks/Their%20Block.xml"] = []byte("not read")
	cpu["blocks/naut_Wash.xml"] = ladder(cpu["blocks/naut_Wash.xml"])
	items := compareSiemensExports("naut_", deployed, cpu)
	want := "Main OUTSIDE, Their Block OUTSIDE, naut_Extra ADDED, naut_OB_main SAME, naut_Tags CHANGED, naut_Wash STOPPED, naut_Wash_DB SAME"
	if got := verdicts(items); got != want {
		t.Fatalf("got %s", got)
	}
	if d := strings.Join(item(t, items, "naut_Wash").Details, " "); !strings.Contains(d, "on the CPU") || !strings.Contains(d, "LAD") {
		t.Errorf("unread: %s", d)
	}
}

// pullRig is a deployed project whose fake agent exports TIA's own XML: the
// deployed set from the archive, cpu after an upload. calls are the
// requests the pull made.
type pullRig struct {
	*deployRig
	front string
	calls []string
	// unnamed drops certificateCheck from the upload's reply.
	unnamed bool
	// doubt has the deploy record say nobody saw a load end.
	doubt bool
}

const pullPin = "ab" + "cdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcdabcd"

func newPullRig(t *testing.T, cpu map[string][]byte) *pullRig {
	t.Helper()
	r := &pullRig{deployRig: newDeployRig(t)}
	r.deployed()
	r.fake.SetExportXML(pullExports(t, "deployed"), cpu)
	r.fake.SetCertificate(tiadtest.CertificateScript{Presented: pullPin})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		body, _ := io.ReadAll(q.Body)
		q.Body = io.NopCloser(bytes.NewReader(body))
		if q.Method != http.MethodGet {
			r.calls = append(r.calls, q.Method+" "+q.URL.Path+" "+string(body))
		}
		if r.doubt && strings.Contains(q.URL.Path, "/deploys") {
			rec := httptest.NewRecorder()
			r.fake.ServeHTTP(rec, q)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(rec.Code)
			_, _ = w.Write(doubtful(rec.Body.Bytes()))
			return
		}
		if !r.unnamed || !strings.HasSuffix(q.URL.Path, "/upload") {
			r.fake.ServeHTTP(w, q)
			return
		}
		rec := httptest.NewRecorder()
		r.fake.ServeHTTP(rec, q)
		var reply map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			t.Errorf("the upload's reply: %v %s", err, rec.Body)
		}
		data, _ := reply["data"].(map[string]any)
		if data["certificateCheck"] == nil {
			t.Errorf("the upload's reply names no certificate check to drop: %s", rec.Body)
		}
		delete(data, "certificateCheck")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rec.Code)
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(srv.Close)
	r.front = srv.URL
	return r
}

func (r *pullRig) pull(args ...string) (stdout, stderr string, code int) {
	r.t.Helper()
	var out, errs bytes.Buffer
	o := siemensPullOptions{stdout: &out, stderr: &errs, getenv: func(k string) string { return r.env()[k] }}
	args = append(append([]string{"--agent", r.front}, args...), r.dir)
	if err := parseSiemensPullFlags(&o, args, &errs); err != nil {
		return out.String(), errs.String(), 2
	}
	code = siemensPull(context.Background(), o)
	return out.String(), errs.String(), code
}

func dirSum(t *testing.T, dir string) string {
	t.Helper()
	var s strings.Builder
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		s.WriteString(p + " " + sumOf(b) + "\n")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return s.String()
}

func (r *pullRig) noSessions() {
	r.t.Helper()
	ss, err := tiad.New(r.url, r.token).Sessions(context.Background())
	if err != nil || len(ss) != 0 {
		r.t.Errorf("sessions left: %+v %v", ss, err)
	}
}

// TestSiemensPullCheck: the whole command against the fake agent. It names
// the changed block, and writes nothing: no project file, no load, no save,
// and it works in projects of its own.
func TestSiemensPullCheck(t *testing.T) {
	r := newPullRig(t, pullExports(t, "edited"))
	before := dirSum(t, r.dir)
	out, errs, code := r.pull("--check", "--trust-certificate", pullPin)
	if code != 0 {
		t.Fatalf("exit %d:\n%s%s", code, out, errs)
	}
	for _, want := range []string{"CHANGED fb naut_Wash", "SAME    ob naut_OB_main", "T#10S", "compared, the CPU showed exactly the pinned",
		"CHANGED: 1 block(s) changed, 0 new", "not covered: hardware"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if got := dirSum(t, r.dir); got != before {
		t.Errorf("the project changed:\n%s\n%s", before, got)
	}
	var projects []string
	for _, c := range r.calls {
		method, rest, _ := strings.Cut(c, " ")
		p, body, _ := strings.Cut(rest, " ")
		for _, no := range []string{"/download", "/save", "/software", "/station", "/compile", "/online"} {
			if strings.HasSuffix(p, no) {
				t.Errorf("the check called %s %s", method, p)
			}
		}
		if p == "/v1/projects" || p == "/v1/projects/adopt" {
			var b struct{ Name string }
			if err := json.Unmarshal([]byte(body), &b); err != nil {
				t.Fatal(err)
			}
			projects = append(projects, b.Name)
		}
	}
	if len(projects) != 2 || projects[0] == projects[1] {
		t.Fatalf("projects made: %q", projects)
	}
	for _, p := range projects {
		if siemensProjectName(p) == p {
			t.Errorf("project %q is a name a deploy could use", p)
		}
	}
	if n := len(r.downloads()); n != 1 {
		t.Errorf("downloads: %d, want the deploy's one", n)
	}
	r.noSessions()
}

func TestSiemensPullCheckJSON(t *testing.T) {
	cpu := pullExports(t, "running")
	cpu["blocks/naut_Wash.xml"] = ladder(cpu["blocks/naut_Wash.xml"])
	r := newPullRig(t, cpu)
	out, errs, code := r.pull("--check", "--json", "--trust-certificate", pullPin)
	if code != exitPullStopped {
		t.Fatalf("a block that cannot be read: exit %d:\n%s%s", code, out, errs)
	}
	var rep siemensPullReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, out)
	}
	if rep.OK || !rep.Stopped || rep.Summary["stopped"] != 1 || rep.Summary["same"] != 3 || rep.Deploy == "" || rep.Address != deployCPU {
		t.Fatalf("%+v", rep)
	}
	if got := verdicts(rep.Items); got != only("naut_Wash", "STOPPED") {
		t.Fatalf("got %s", got)
	}
}

// TestSiemensPullWrongPin: a CPU that shows another certificate is not
// read, and nothing is called the same.
func TestSiemensPullWrongPin(t *testing.T) {
	r := newPullRig(t, pullExports(t, "running"))
	out, errs, code := r.pull("--check", "--trust-certificate", strings.Repeat("0", 64))
	if code != 1 || strings.Contains(out, "SAME") || !strings.Contains(errs, "upload:") {
		t.Fatalf("exit %d:\n%s%s", code, out, errs)
	}
	r.noSessions()
}

func TestSiemensPullNeedsADeploy(t *testing.T) {
	r := &pullRig{deployRig: newDeployRig(t)}
	r.front = r.url
	out, errs, code := r.pull("--check", "--trust-certificate", pullPin)
	if code != 1 || !strings.Contains(errs, "no deploy record") {
		t.Fatalf("exit %d:\n%s%s", code, out, errs)
	}
}

func TestSiemensPullFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "--trust-certificate is required"},
		{[]string{"--check"}, "--trust-certificate is required"},
		{[]string{"--check", "--trust-certificate", "abc"}, "not a SHA-256"},
		{[]string{"--check", "--trust-certificate", pullPin, "a", "b"}, "one project directory"},
	} {
		var errs bytes.Buffer
		if err := parseSiemensPullFlags(&siemensPullOptions{}, tc.args, &errs); err == nil || !strings.Contains(errs.String(), tc.want) {
			t.Errorf("%q: %v %s", tc.args, err, errs.String())
		}
	}
}

// TestSiemensPullStartValue: a start value is part of the program (a running
// value, which no export holds, is not).
func TestSiemensPullStartValue(t *testing.T) {
	deployed := pullExports(t, "deployed")
	items := compareSiemensExports("naut_", deployed, editExport(t, deployed, "naut_Tags", "T#30S", "T#45S"))
	if got := verdicts(items); got != only("naut_Tags", "CHANGED") {
		t.Fatalf("got %s", got)
	}
	if d := strings.Join(item(t, items, "naut_Tags").Details, "\n"); !strings.Contains(d, "T#45S") {
		t.Errorf("the new start value is not shown:\n%s", d)
	}
}

// TestSiemensPullOutsideIsNotSame: a difference in a block that is not
// nautilus's never ends in SAME.
func TestSiemensPullOutsideIsNotSame(t *testing.T) {
	cpu := pullExports(t, "running")
	cpu["blocks/Main.xml"] = append(slices.Clone(cpu["blocks/Main.xml"]), ' ')
	r := newPullRig(t, cpu)
	out, errs, code := r.pull("--check", "--trust-certificate", pullPin)
	if code != 0 || strings.Contains(out, "SAME: the CPU") {
		t.Fatalf("exit %d:\n%s%s", code, out, errs)
	}
	if want := "CHANGED: 0 block(s) changed, 0 new and 1 outside nautilus's"; !strings.Contains(out, want) {
		t.Errorf("missing %q in\n%s", want, out)
	}
}

// TestSiemensPullNothingCompared: with no block of the prefix on either
// side (the prefix changed since the deploy), nothing is called the same.
func TestSiemensPullNothingCompared(t *testing.T) {
	r := newPullRig(t, pullExports(t, "running"))
	manifest := filepath.Join(r.dir, "nautilus.yaml")
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	const head = "  siemens:\n"
	if !bytes.Contains(b, []byte(head)) {
		t.Fatalf("manifest:\n%s", b)
	}
	if err := os.WriteFile(manifest, bytes.Replace(b, []byte(head), []byte(head+"    block-prefix: x_\n"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errs, code := r.pull("--check", "--trust-certificate", pullPin)
	if code != 0 || strings.Contains(out, "SAME: the CPU") || !strings.Contains(out, `no block named "x_`) {
		t.Fatalf("exit %d:\n%s%s", code, out, errs)
	}
}

// TestSiemensPullOldAgent: an agent that takes a pin it compared with
// nothing gets no request that could reach the CPU or leave a project.
func TestSiemensPullOldAgent(t *testing.T) {
	r := newPullRig(t, pullExports(t, "running"))
	r.fake.OldCertificateCheck = true
	out, errs, code := r.pull("--check", "--trust-certificate", pullPin)
	if code != 1 || !strings.Contains(errs, "#2218") {
		t.Fatalf("exit %d:\n%s%s", code, out, errs)
	}
	if len(r.calls) != 0 {
		t.Errorf("calls: %q", r.calls)
	}
}

// TestSiemensPullExportDirPerRun: what an interrupted run left in an export
// directory is never in the next one's way.
func TestSiemensPullExportDirPerRun(t *testing.T) {
	r := newPullRig(t, pullExports(t, "running"))
	var dirs []string
	for range 2 {
		if out, errs, code := r.pull("--check", "--trust-certificate", pullPin); code != 0 {
			t.Fatalf("exit %d:\n%s%s", code, out, errs)
		}
	}
	for _, c := range r.calls {
		_, rest, _ := strings.Cut(c, " ")
		p, body, _ := strings.Cut(rest, " ")
		if strings.HasSuffix(p, "/export") {
			var b struct{ Dir string }
			if err := json.Unmarshal([]byte(body), &b); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(dirs, b.Dir) {
				t.Errorf("export directory used twice: %s", b.Dir)
			}
			dirs = append(dirs, b.Dir)
		}
	}
	if len(dirs) != 4 {
		t.Fatalf("exports: %q", dirs)
	}
}

// TestSiemensPullBlockGroupNamedTypes: only the export's own types
// directory holds data types, and two files never count as one block.
func TestSiemensPullBlockGroupNamedTypes(t *testing.T) {
	wash := pullExports(t, "deployed")["blocks/naut_Wash.xml"]
	files := map[string][]byte{"blocks/types/naut_Wash.xml": wash}
	moved := map[string][]byte{"blocks/naut_Wash.xml": wash}
	if got := verdicts(compareSiemensExports("naut_", moved, files)); got != "naut_Wash SAME" {
		t.Errorf("moved into a group named types: %s", got)
	}
	two := map[string][]byte{"blocks/a/naut_Wash.xml": wash, "blocks/b/naut_Wash.xml": wash}
	if got := verdicts(compareSiemensExports("naut_", two, two)); got != "naut_Wash STOPPED" {
		t.Errorf("two files of one name: %s", got)
	}
}

// TestSiemensPullUnshownDifference: exports that differ in what neither the
// reader's diff nor the cycle settings hold are not SAME.
func TestSiemensPullUnshownDifference(t *testing.T) {
	deployed := pullExports(t, "deployed")
	items := compareSiemensExports("naut_", deployed, editExport(t, deployed, "naut_Wash", "<Number>1<", "<Number>7<"))
	if got := verdicts(items); got != only("naut_Wash", "CHANGED") {
		t.Fatalf("got %s", got)
	}
}

// TestSiemensPullUnnamedCertificateCheck: an agent that does not say what it
// compared the pin with is a warning in the report, not a line that passes by.
func TestSiemensPullUnnamedCertificateCheck(t *testing.T) {
	r := newPullRig(t, pullExports(t, "running"))
	r.unnamed = true
	out, errs, code := r.pull("--check", "--json", "--trust-certificate", pullPin)
	var rep siemensPullReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil || code != 0 {
		t.Fatalf("exit %d: %v\n%s%s", code, err, out, errs)
	}
	if !slices.ContainsFunc(rep.Warnings, func(w string) bool { return strings.Contains(w, "does not say what it compared") }) {
		t.Errorf("warnings: %q", rep.Warnings)
	}
}
