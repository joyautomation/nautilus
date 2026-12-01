package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	problem "github.com/joyautomation/nautilus/internal/report"
)

// The canary project for naut report (#1600 R2). Each place a name can
// come from carries one ORDINARY word, one the scrubber's vocabulary
// keeps when nothing declares it: so the word is gone from the report
// only if naut report found it and handed it to the scrubber. (A name
// like CanaryPump_7 would be scrubbed by the identifier rule anyway, and
// would prove nothing about the wiring.)
var canarySources = map[string]string{
	"project name (manifest name:, four words)": "south",
	"tag in a second YAML document":             "flow",
	"auth user spelled like a key of ours":      "scan",
	"enumeration value":                         "valve",
	"mimic equipment id (JSON)":                 "east",
	"tag file in a symlinked folder":            "socket",
	"tag file under vendor/":                    "relay",
	"alarm name with punctuation":               "mountain",
	"subfolder, through check's output":         "street",
	"free-text alarm class":                     "square",
	"drawing component":                         "rack",
	"drawing binding (a map)":                   "shelf",
	"drawing object key":                        "bell",
	"subfolder nothing names":                   "lane",
	"folder of a file a value names":            "port",
	"drawing prop text":                         "peak",
	"variable check refuses (AT)":               "gauge",
	"failed command's argument":                 "level",
	"tag (manifest tags:)":                      "salt",
	"tag in a tag file":                         "cookie",
	"channel":                                   "wave",
	"driver":                                    "delta",
	"auth user":                                 "fire",
	"auth area":                                 "press",
	"alarm id":                                  "gate",
	"tag-meta entry (a mapping key)":            "apple",
	"program (PROGRAM in a source)":             "station",
	"function block (FUNCTION_BLOCK)":           "window",
	"variable (VAR … END_VAR)":                  "anchor",
	"struct member (TYPE … STRUCT)":             "paper",
	"SFC step":                                  "island",
	"SFC transition (named, no colon)":          "white",
	"host name":                                 "table",
	"OS user login":                             "fan",
	"OS user full name":                         "green",
	"project folder":                            "field",
	"working directory":                         "center",
	"test file expectation (a key)":             "red",
	"virtual device (virtual-devices)":          "light",
	"identifier in a long description":          "heater",
	"description, a short phrase":               "north",
	"value in a YAML that does not load":        "motor",
	"list item in a YAML that does not load":    "black",
}

// writeCanaryProject lays the canary project out under root and returns
// its directory.
func writeCanaryProject(t *testing.T, root string, brokenManifest bool) string {
	t.Helper()
	dir := filepath.Join(root, "field")
	files := map[string]string{
		"nautilus.yaml": `name: South West Power Pump
tag-files: [tags/extra.yaml, lib2/more.yaml, vendor/tags.yaml, street/a.yaml, street/b.yaml]
tasks:
  - program: prog.st
    scan: 100ms
tags:
  - { name: salt, role: input, type: BOOL, desc: "north" }
  - { name: CanaryPump_7, role: output, type: REAL }
  - { name: CanaryMixer, role: state, type: BOOL, desc: "runs when salt AND heater_1 OR NOT salt" }
tag-meta:
  apple: { unit: psi }
channels:
  - { name: wave, type: eip, host: "10.99.88.77" }
drivers:
  - { name: delta, type: modbus, host: canary-plc.example.com }
auth:
  areas:
    press: { tags: [salt] }
  users:
    fire: [{ role: operator, areas: [press] }]
    scan: [{ role: viewer }]
alarms:
  defs:
    - { id: gate, tag: salt, name: "Canary tank high" }
    - { id: CanaryHigh, tag: salt, name: "Mountain Field (Bay 2)", class: Square Crew }
`,
		"tags/extra.yaml":   "- { name: cookie, role: input, type: BOOL }\n---\n- { name: flow, role: input, type: BOOL }\n",
		"bridge.mimic.json": `{"equipment":[{"id":"east","label":"Canary Lift","component":"Rack","bind":{"pv":"Shelf"},"props":{"heading":"Peak Hill","Bell":"on"}}],"pipes":[{"from":"east","to":"CanaryWell"}]}`,
		"vendor/tags.yaml":  "- { name: relay, role: input, type: BOOL }\n",
		// The same tag in two files of one subfolder: check names the
		// folder in its own message.
		"street/a.yaml":   "- { name: CanaryTwice, role: input, type: BOOL }\n",
		"street/b.yaml":   "- { name: CanaryTwice, role: input, type: BOOL }\n",
		"lane/notes.yaml": "note: kept here\n",
		"notes/refs.yaml": "see: port/thing.yaml\n",
		"io.st":           "PROGRAM CanaryIO\nVAR\n  gauge AT %QX0.0 : BOOL;\nEND_VAR\nEND_PROGRAM\n",
		"names.st":        "TYPE CanaryState : (valve, CanaryRun);\nEND_TYPE\n",
		"prog.st": `PROGRAM station
VAR
  anchor, CanaryLocal : INT;
  w : window;
END_VAR
anchor := anchor + 1;
undefined_canary_thing := 2;
END_PROGRAM

FUNCTION_BLOCK window
VAR_INPUT
  IN : BOOL;
END_VAR
END_FUNCTION_BLOCK

TYPE CanaryRecord :
STRUCT
  paper, CanaryOther : REAL;
END_STRUCT
END_TYPE
`,
		"fill.sfc":             "PROGRAM CanaryFill\nINITIAL_STEP island:\nEND_STEP\nTRANSITION white FROM island TO island := TRUE;\nEND_TRANSITION\nEND_PROGRAM\n",
		"virtual-devices.yaml": "devices:\n  - name: light\n    profile: abb-acs355-fmbt21\n",
		"bridge_test.yaml":     "tests:\n  - name: canary run\n  - name: checks that the tank stops when high\n    steps:\n      - expect: { red: true }\n",
		"notes/broken.yaml":    "key: [unclosed\nother: motor\nlist: [black, x\n",
	}
	if brokenManifest {
		files["nautilus.yaml"] = "name: bridge\n\ttags: [salt\n" + files["nautilus.yaml"]
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A lib folder linked in from elsewhere (copied where links are not
	// allowed).
	elsewhere := filepath.Join(root, "shared-lib")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(elsewhere, "more.yaml"), []byte("- { name: socket, role: input, type: BOOL }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, "lib2")); err != nil {
		t.Logf("no symbolic links here (%v): copying lib2", err)
		if err := os.CopyFS(filepath.Join(dir, "lib2"), os.DirFS(elsewhere)); err != nil {
			t.Fatal(err)
		}
	}
	// The audit journal: refusals by a canary user on canary targets.
	day := time.Now().UTC()
	var j strings.Builder
	for i, e := range []struct{ action, result, class string }{
		{"tag.write", "refused", "auth"}, {"tag.write", "refused", "auth"},
		{"force.set", "refused", "gate"}, {"tag.write", "ok", ""}, {"alarm.ack", "error", "store"},
	} {
		fmt.Fprintf(&j, `{"id":"%d","ts":%q,"user":"user:fire","source":"http","action":%q,"target":"salt","before":"CanaryOld","after":"10.99.88.77","result":%q,"detail":{"class":%q,"from":"canary-laptop"}}`+"\n",
			i, day.Add(-time.Duration(i)*time.Minute).Format(time.RFC3339Nano), e.action, e.result, e.class)
	}
	if err := os.MkdirAll(filepath.Join(dir, "audit"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "audit", "audit-"+day.Format("20060102")+".jsonl"), []byte(j.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// neutralDir is a temporary folder whose path names nothing: t.TempDir's
// carries the test's name, whose words the folder rule would declare.
func neutralDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "nr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// canaryEnv is a canary machine: its host, user and working directory are
// canary words too.
func canaryEnv(root string, opened *[]string) reportEnv {
	return reportEnv{
		hostname:  func() (string, error) { return "table.canary-site.local", nil },
		user:      func() []string { return []string{"CANARYDOM\\fan", "Green Canaryson", "fan"} },
		cwd:       func() (string, error) { return filepath.Join(root, "center"), nil },
		now:       func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local) },
		osRelease: func() string { return "canaryos 1.2" },
		check:     checkForReport,
		open: func(link string) error {
			if opened != nil {
				*opened = append(*opened, link)
			}
			return nil
		},
		stdinData: func(io.Reader) bool { return false },
		warn:      func(string) {},
	}
}

// canaryErrors are error lines that name every canary word, as a failing
// command would print them.
func canaryErrors() string {
	var b strings.Builder
	words := map[string]bool{}
	var list []string
	for _, w := range canarySources {
		if !words[w] {
			words[w] = true
			list = append(list, w)
		}
	}
	sort.Strings(list)
	// Four words a line, so every word fits in the lines a report keeps
	// (MaxErrors, one kept free for a check that cannot run): a word cut
	// off would be a word never tested.
	lines := 0
	for i := 0; i < len(list); i += 4 {
		fmt.Fprintf(&b, "error: %s refused the write\n", strings.Join(list[i:min(i+4, len(list))], " and "))
		lines++
	}
	b.WriteString("dial tcp 10.99.88.77:502: connection refused (CanaryPump_7 on canary-plc.example.com)\n")
	if lines+1 > problem.MaxErrors-1 {
		panic(fmt.Sprintf("canaryErrors makes %d lines; a report keeps %d: put more words on a line", lines+1, problem.MaxErrors-1))
	}
	return b.String()
}

// reportOutputs runs naut report on the canary project and returns all a
// person could send: what it printed, the file, and the two links decoded.
func reportOutputs(t *testing.T, broken bool, extra ...string) (all string, opened []string) {
	t.Helper()
	root := neutralDir(t)
	dir := writeCanaryProject(t, root, broken)
	// The project is given through a link, as a checkout often is.
	if link := filepath.Join(root, "link"); os.Symlink(dir, link) == nil {
		dir = link
	}
	out := filepath.Join(root, "nautilus-report-2026-12-01.md")
	args := append([]string{"--project", dir, "--out", out, "--stdin-errors"}, extra...)
	args = append(args, "siemens", "deploy", "level", "--target=CanarySecret", "-m", "bridge.yaml")
	var stdout, stderr bytes.Buffer
	env := canaryEnv(root, &opened)
	if code := reportMain(args, env, strings.NewReader(canaryErrors()), &stdout, &stderr); code != 0 {
		t.Fatalf("naut report exit %d: %s", code, stderr.String())
	}
	file, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	// "Wrote <the path you gave>" is the one place the local path shows:
	// it tells the person where the file is, and is never in a link.
	all = strings.Replace(stdout.String(), "Wrote "+out+".", "Wrote <out>.", 1) + "\n" + stderr.String() + "\n" + string(file)
	for _, l := range regexp.MustCompile(`(?:https://|mailto:)\S+`).FindAllString(stdout.String(), -1) {
		dec, err := url.QueryUnescape(l)
		if err != nil {
			t.Fatalf("link does not decode: %v", err)
		}
		all += "\n" + dec
	}
	for _, l := range opened {
		dec, _ := url.QueryUnescape(l)
		all += "\n" + dec
	}
	return all, opened
}

func canaryLeaks(all string) []string {
	var leaks []string
	lower := strings.ToLower(all)
	for src, w := range canarySources {
		if regexp.MustCompile(`(^|[^a-z])` + w + `([^a-z]|$)`).MatchString(lower) {
			leaks = append(leaks, fmt.Sprintf("%s %q", src, w))
		}
	}
	if i := strings.Index(lower, "canary"); i >= 0 {
		leaks = append(leaks, "canary at: "+all[max(0, i-30):min(len(all), i+30)])
	}
	for _, s := range []string{"10.99.88.77", "canarysecret", "bridge.yaml", "canary-laptop", "canaryold"} {
		if strings.Contains(lower, s) {
			leaks = append(leaks, s)
		}
	}
	return leaks
}

// Each canary word is one the scrubber keeps when nothing declares it;
// otherwise the canary test below proves nothing about naut report.
func TestCanaryWordsAreOrdinary(t *testing.T) {
	if !schemaKey("scan") {
		t.Error(`"scan" is no longer a key of ours: pick another for the auth user spelled like one`)
	}
	s := problem.NewScrubber(nil)
	for src, w := range canarySources {
		if got := s.Text("error: " + w + " refused"); got != "error: "+w+" refused" {
			t.Errorf("%s: %q is not a vocabulary word (scrubbed to %q): pick another", src, w, got)
		}
	}
}

// TestReportLeavesNoCanary: nothing the canary project, machine or user is
// called reaches the screen, the file, the issue link or the e-mail.
func TestReportLeavesNoCanary(t *testing.T) {
	all, _ := reportOutputs(t, false)
	for _, l := range canaryLeaks(all) {
		t.Errorf("the report names %s", l)
	}
	// check ran and said something: names reach a report through it too.
	if !regexp.MustCompile(`### naut check\n\n[0-9]+ error\(s\)[^\n]*\n\n\| Severity[^\n]*\n\|---[^\n]*\n\| error`).MatchString(all) {
		t.Error("the report has no check findings: the canary project's check must fail")
	}
	// And it still says what it is for.
	for _, want := range []string{"siemens deploy", "--target", "-m", "tag.write", "force.set", "contact@joyautomation.com", "PUBLIC"} {
		if !strings.Contains(all, want) {
			t.Errorf("the report lacks %q", want)
		}
	}
	if t.Failed() {
		t.Log(all)
	}
}

// A manifest that does not load is when a report is most wanted: the
// report is still made, and its names are still taken out.
func TestReportWithAManifestThatDoesNotLoad(t *testing.T) {
	all, _ := reportOutputs(t, true)
	for _, l := range canaryLeaks(all) {
		t.Errorf("the report names %s", l)
	}
}

func TestReportAuditCountsOnly(t *testing.T) {
	root := neutralDir(t)
	dir := writeCanaryProject(t, root, false)
	// Refusals older than a week are not counted.
	old := time.Now().UTC().Add(-8 * 24 * time.Hour)
	line := fmt.Sprintf(`{"id":"old","ts":%q,"user":"anonymous","action":"tag.write","result":"refused","detail":{"class":"auth"}}`+"\n", old.Format(time.RFC3339Nano))
	if err := os.WriteFile(filepath.Join(dir, "audit", "audit-"+old.Format("20060102")+".jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	got := auditRefusals(dir, "", time.Now())
	want := []problem.Refusal{
		{Action: "tag.write", Result: "refused", Class: "auth", Count: 2},
		{Action: "alarm.ack", Result: "error", Class: "store", Count: 1},
		{Action: "force.set", Result: "refused", Class: "gate", Count: 1},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("refusals = %v, want %v", got, want)
	}
	// A journal the manifest puts outside the project is not read, even
	// when there is one there.
	elsewhere := filepath.Join(root, "elsewhere")
	if err := os.CopyFS(elsewhere, os.DirFS(filepath.Join(dir, "audit"))); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../elsewhere", filepath.Join(dir, "audit")} {
		m := "name: bridge\naudit: { path: " + path + " }\n"
		if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(m), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := auditRefusals(dir, "", time.Now()); got != nil {
			t.Errorf("audit.path %s: read %v, want nothing (outside the project, or not relative)", path, got)
		}
	}
}

func TestReportOpenAndMailto(t *testing.T) {
	_, opened := reportOutputs(t, false)
	if len(opened) != 0 {
		t.Errorf("without --open or --mailto, opened %v", opened)
	}
	_, opened = reportOutputs(t, false, "--open")
	if len(opened) != 1 || !strings.HasPrefix(opened[0], issueBase+"?") {
		t.Errorf("--open opened %v, want the issue form", opened)
	}
	_, opened = reportOutputs(t, false, "--mailto")
	if len(opened) != 1 || !strings.HasPrefix(opened[0], "mailto:"+supportEmail+"?") {
		t.Errorf("--mailto opened %v, want an e-mail to %s", opened, supportEmail)
	}

	root := neutralDir(t)
	dir := writeCanaryProject(t, root, false)
	var stdout, stderr bytes.Buffer
	env := canaryEnv(root, nil)
	if code := reportMain([]string{"--project", dir, "--out", filepath.Join(root, "both.md"), "--open", "--mailto"}, env, strings.NewReader(""), &stdout, &stderr); code != 2 {
		t.Errorf("--open --mailto: exit %d, want 2", code)
	}
	// A browser that does not start: the link is still printed, the
	// failure said.
	env.open = func(string) error { return errors.New("no display") }
	stdout.Reset()
	stderr.Reset()
	out := filepath.Join(root, "nautilus-report-2026-12-01.md")
	if code := reportMain([]string{"--project", dir, "--out", out, "--open"}, env, strings.NewReader(""), &stdout, &stderr); code != 1 {
		t.Errorf("--open with no browser: exit %d, want 1", code)
	}
	if !strings.Contains(stdout.String(), issueBase+"?") || !strings.Contains(stderr.String(), "no display") {
		t.Errorf("--open with no browser: stdout %q stderr %q", stdout.String(), stderr.String())
	}
}

// Error lines are read from standard input only when asked, or when it is
// a file or a pipe: a bare `naut report` at a terminal does not wait.
func TestReportReadsStdinOnlyWhenGiven(t *testing.T) {
	root := neutralDir(t)
	dir := writeCanaryProject(t, root, false)
	out := filepath.Join(root, "r.md")
	run := func(data bool, args ...string) string {
		env := canaryEnv(root, nil)
		env.stdinData = func(io.Reader) bool { return data }
		var stdout, stderr bytes.Buffer
		reportMain(append([]string{"--project", dir, "--out", out}, args...), env, strings.NewReader("error: connection refused\n"), &stdout, &stderr)
		return stdout.String()
	}
	if strings.Contains(run(false), "connection refused") {
		t.Error("read a terminal's standard input without --stdin-errors")
	}
	if !strings.Contains(run(false, "--stdin-errors"), "connection refused") {
		t.Error("--stdin-errors did not read standard input")
	}
	if !strings.Contains(run(true), "connection refused") {
		t.Error("a piped standard input was not read")
	}
}

// The command is naut's own words and its flags' names: never a value, a
// path or an argument, even one that is an ordinary word.
func TestReportCommandKeepsNoValues(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		want, rest string
	}{
		{[]string{"naut", "siemens", "deploy", "--target=CanarySecret", "-m", "canary.yaml", "./canary-dir", "--force"}, "[siemens deploy] [--target -m --force]", "[CanarySecret canary.yaml ./canary-dir]"},
		{[]string{"deploy", "bridge"}, "[deploy] []", "[bridge]"},
		{[]string{"bridge", "deploy"}, "[] []", "[bridge deploy]"},
		{[]string{"logix", "write", "salt", "check"}, "[logix write] []", "[salt check]"},
	} {
		c, rest := failedCommand(tc.args)
		if got := fmt.Sprint(c.Verb, c.Flags); got != tc.want || fmt.Sprint(rest) != tc.rest {
			t.Errorf("%v: command %s rest %v, want %s rest %s", tc.args, got, rest, tc.want, tc.rest)
		}
	}
	// Every command main dispatches is a verb a report keeps.
	for _, cmd := range dispatchedCommands(t) {
		if !nautCommands[cmd] {
			t.Errorf("naut %s is not in nautCommands", cmd)
		}
	}
}

// dispatchedCommands are the commands main.go's switch dispatches.
func dispatchedCommands(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(string(src), "switch os.Args[1] {")
	body, _, _ = strings.Cut(body, "default:")
	var out []string
	for _, m := range regexp.MustCompile(`case "([a-z][a-z0-9-]*)"`).FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	if len(out) < 30 {
		t.Fatalf("found only %d commands in main.go's switch", len(out))
	}
	return out
}

func TestParseCheckLines(t *testing.T) {
	out := strings.Join([]string{
		"programs/main.st:3:5: error: undefined variable x",
		`C:\plant\lib\util.st:12:1: warning: unused y [ST042]`,
		"nautilus.yaml: 14 alarm definitions",
		"nautilus.yaml: yaml: unmarshal errors:",
		"  line 9: field x not found",
		"nautilus.yaml: warning: devices: rows are declared but there is no alarms: section",
		"main.ld:7:1: logix target: no Logix spelling for this [logix/expr]",
		"plc.yaml:2:1: siemens target: warning: REAL to INT [siemens/real-int]",
		"something with no file at all",
		"naut check: open lib: permission denied",
		"naut check: 3 file(s), 1 with errors",
	}, "\n")
	c := parseCheck(out, true)
	type row struct {
		sev, kind, rule string
		line            int
		msg             string
	}
	var got []row
	for _, d := range c.Diagnostics {
		got = append(got, row{d.Severity, d.FileKind, d.Rule, d.Line, d.Message})
	}
	want := []row{
		{"error", ".st", "uncoded", 3, "undefined variable x"},
		{"warning", ".st", "ST042", 12, "unused y"},
		{"info", "nautilus.yaml", "uncoded", 0, "14 alarm definitions"},
		{"error", "nautilus.yaml", "uncoded", 0, "yaml: unmarshal errors: line 9: field x not found"},
		{"warning", "nautilus.yaml", "uncoded", 0, "devices: rows are declared but there is no alarms: section"},
		{"error", ".ld", "logix/expr", 7, "logix target: no Logix spelling for this"},
		{"warning", ".yaml", "siemens/real-int", 2, "REAL to INT"},
		{"info", "other", "uncoded", 0, "something with no file at all"},
		{"error", "other", "uncoded", 0, "open lib: permission denied"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("parsed\n %v\nwant\n %v", got, want)
	}
	if c.Errors != 4 || c.Warnings != 3 || c.Infos != 2 {
		t.Errorf("counts %d/%d/%d, want 4/3/2", c.Errors, c.Warnings, c.Infos)
	}
	// A passing check's lines without a severity are its summaries: info.
	if d := parseCheck("nautilus.yaml: 14 alarm definitions\n", false).Diagnostics[0]; d.Severity != "info" {
		t.Errorf("a passing check's summary line is %s, want info", d.Severity)
	}
}

// A report too long for a link is cut at a line, its code block closed,
// with a note to attach the file.
func TestReportIssueURLIsBounded(t *testing.T) {
	r := problem.Report{Naut: "v0.23.1", Go: "go1.25.5", OS: "linux", Arch: "amd64", Check: &problem.CheckSummary{}}
	for i := 0; i < 3; i++ {
		r.Check.Diagnostics = append(r.Check.Diagnostics, problem.Diagnostic{Rule: "uncoded", Severity: "error", FileKind: ".st", Line: i, Message: "the value is out of range"})
	}
	// Long error lines: the cut lands inside their code block.
	for i := 0; i < problem.MaxErrors; i++ {
		r.Errors = append(r.Errors, strings.Repeat("refused <|> ", 16))
	}
	safe := r.Scrubbed(problem.NewScrubber(nil))
	u := issueURL(safe, "nautilus-report-2026-12-01.md")
	if len(u) > maxIssueURL {
		t.Fatalf("issue link is %d bytes, over %d", len(u), maxIssueURL)
	}
	q, err := url.ParseQuery(strings.SplitN(u, "?", 2)[1])
	if err != nil {
		t.Fatal(err)
	}
	body := q.Get("report")
	if !strings.Contains(body, "cut short here") || !strings.Contains(body, "nautilus-report-2026-12-01.md") {
		t.Errorf("a cut report does not say so: %q", body[max(0, len(body)-200):])
	}
	if !strings.Contains(body, "### Recent errors") || strings.Count(body, "refused") == 0 {
		t.Fatalf("the cut is not inside the errors block: %q", body)
	}
	if strings.Count(body, "```")%2 != 0 {
		t.Error("a cut report leaves its code block open")
	}
	if q.Get("template") != "problem_report.yml" || q.Get("version") == "" || q.Get("platform") == "" {
		t.Errorf("issue link fields: %v", q)
	}
	if m := mailtoURL(safe, "x.md"); len(m) > 2000 {
		t.Errorf("mailto link is %d bytes, over 2000", len(m))
	}
}

// The preview marks every span the scrubber replaced: with the marks
// taken out, no placeholder is left unmarked.
func TestReportPreviewMarksEveryReplacement(t *testing.T) {
	root := neutralDir(t)
	dir := writeCanaryProject(t, root, false)
	env := canaryEnv(root, nil)
	env.stdoutTTY = true
	var stdout, stderr bytes.Buffer
	if code := reportMain([]string{"--project", dir, "--out", filepath.Join(root, "r.md"), "--stdin-errors"}, env, strings.NewReader(canaryErrors()+`error: "a quoted canary thing" failed`+"\n"), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	preview, _, _ := strings.Cut(stdout.String(), "Every <…>")
	marked := regexp.MustCompile("\x1b\\[7m([^\x1b]*)\x1b\\[0m")
	n := len(marked.FindAllString(preview, -1))
	if n < len(canarySources)/2 {
		t.Errorf("only %d marked spans", n)
	}
	if !strings.Contains(preview, "\x1b[7m\"…\"\x1b[0m") {
		t.Error("replaced quoted text is not marked")
	}
	rest := marked.ReplaceAllString(preview, "")
	if m := regexp.MustCompile(`<[a-z]{1,12}[0-9]*>|&lt;[a-z]{1,12}[0-9]*&gt;|"…"`).FindString(rest); m != "" {
		t.Errorf("unmarked replacement %q in the preview", m)
	}
	// Not on a terminal: no escape codes in what is piped on.
	env.stdoutTTY = false
	stdout.Reset()
	reportMain([]string{"--project", dir, "--out", filepath.Join(root, "r.md")}, env, strings.NewReader(""), &stdout, &stderr)
	if strings.Contains(stdout.String(), "\x1b[") {
		t.Error("escape codes in output that is not a terminal")
	}
}

// What helps a reader stays: a type, a protocol, a two-letter word a pin
// is called (IN), a word of a file the project names.
func TestReportKeepsOrdinaryText(t *testing.T) {
	root := neutralDir(t)
	dir := writeCanaryProject(t, root, false)
	// "extra" is also a word of a file the manifest names (tags/extra.yaml).
	lines := "error: expected BOOL, got REAL from modbus\nerror: a value is not in range\nerror: an extra value\nerror: it stops when asked\n"
	for _, l := range strings.Split(strings.TrimSpace(lines), "\n") {
		if got := problem.NewScrubber(nil).Text(l); got != l {
			t.Fatalf("precondition: %q scrubs to %q with nothing declared", l, got)
		}
	}
	var stdout, stderr bytes.Buffer
	reportMain([]string{"--project", dir, "--out", filepath.Join(root, "r.md"), "--stdin-errors"}, canaryEnv(root, nil), strings.NewReader(lines), &stdout, &stderr)
	for _, l := range strings.Split(strings.TrimSpace(lines), "\n") {
		if !strings.Contains(stdout.String(), l) {
			t.Errorf("the report lost %q", l)
		}
	}
}

// Only the last error lines are kept: a failing command's error is at its
// end.
func TestReportKeepsTheLastErrorLines(t *testing.T) {
	var in strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&in, "line %d\n\n", i)
	}
	got := lastLines(strings.NewReader(in.String()), problem.MaxErrors)
	if len(got) != problem.MaxErrors || got[0] != "line 11" || got[len(got)-1] != "line 30" {
		t.Errorf("kept %v", got)
	}
}

// A file or a pipe on standard input is read without the flag; a
// device (a terminal is one) is not.
func TestStdinIsData(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "err")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if !stdinIsData(f) || !stdinIsData(r) {
		t.Error("a file or a pipe is not read")
	}
	if stdinIsData(strings.NewReader("x")) {
		t.Error("a reader that is not a file is read")
	}
	if dev, err := os.Open(os.DevNull); err == nil {
		defer dev.Close()
		if stdinIsData(dev) {
			t.Error("a device (as a terminal is) is read")
		}
	}
}

// A report file the person names (--out) is never named in the links: its
// name or folder could be the site's.
func TestReportLinksDoNotNameAnOutFile(t *testing.T) {
	root := neutralDir(t)
	dir := writeCanaryProject(t, root, false)
	var stdout, stderr bytes.Buffer
	var opened []string
	out := filepath.Join(root, "canary-site-report.md")
	if code := reportMain([]string{"--project", dir, "--out", out, "--mailto"}, canaryEnv(root, &opened), strings.NewReader(""), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	links := append(regexp.MustCompile(`https://\S+`).FindAllString(stdout.String(), -1), opened...)
	if len(links) != 2 {
		t.Fatalf("links %v, want the issue and the e-mail", links)
	}
	for _, l := range links {
		dec, _ := url.QueryUnescape(l)
		if strings.Contains(strings.ToLower(dec), "canary") {
			t.Errorf("a link names the --out file: %s", dec)
		}
	}
}

// However much is piped in, the last lines are kept; a line too long for
// a buffer is cut, not lost with everything after it.
func TestReportStdinKeepsTheEndOfALongInput(t *testing.T) {
	in := strings.Repeat("noise line\n", 150000) + strings.Repeat("x", 3<<20) + "\nthe real error\n"
	got := lastLines(strings.NewReader(in), 3)
	if len(got) != 3 || got[2] != "the real error" || len(got[1]) != 4096 || got[0] != "noise line" {
		t.Errorf("kept %d lines, last %q", len(got), got[len(got)-1])
	}
}

// --out never writes over a file that is not an earlier report.
func TestReportOutRefusesAFileOfYours(t *testing.T) {
	root := neutralDir(t)
	dir := writeCanaryProject(t, root, false)
	manifest := filepath.Join(dir, "nautilus.yaml")
	before, _ := os.ReadFile(manifest)
	var stdout, stderr bytes.Buffer
	if code := reportMain([]string{"--project", dir, "--out", manifest}, canaryEnv(root, nil), strings.NewReader(""), &stdout, &stderr); code != 1 {
		t.Errorf("--out over the manifest: exit %d, want 1", code)
	}
	if after, _ := os.ReadFile(manifest); !bytes.Equal(before, after) {
		t.Fatal("--out wrote over the manifest")
	}
	// An earlier report is replaced.
	out := filepath.Join(root, "r.md")
	for i := 0; i < 2; i++ {
		if code := reportMain([]string{"--project", dir, "--out", out}, canaryEnv(root, nil), strings.NewReader(""), &stdout, &stderr); code != 0 {
			t.Fatalf("run %d over an earlier report: exit %d: %s", i, code, stderr.String())
		}
	}
}

// A check that could not run takes a line, and the piped-in lines keep
// their last one.
func TestReportKeepsTheLastPipedLineWhenCheckFails(t *testing.T) {
	root := neutralDir(t)
	dir := writeCanaryProject(t, root, false)
	env := canaryEnv(root, nil)
	env.check = func(string, string) (string, int, error) { return "", 0, errors.New("it broke") }
	var in strings.Builder
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&in, "error: line %d\n", i)
	}
	var stdout, stderr bytes.Buffer
	reportMain([]string{"--project", dir, "--out", filepath.Join(root, "r.md"), "--stdin-errors"}, env, strings.NewReader(in.String()), &stdout, &stderr)
	if !strings.Contains(stdout.String(), "error: line 25") || !strings.Contains(stdout.String(), "naut check could not") {
		t.Errorf("the last piped line or the check failure is missing:\n%s", stdout.String())
	}
}

// Only the files that hold names are read, a big one is skipped out loud,
// and a lockfile's package names ("is", "in") do not take ordinary words
// out of the report.
func TestReportReadsOnlyNameFiles(t *testing.T) {
	root := neutralDir(t)
	dir := writeCanaryProject(t, root, false)
	if err := os.MkdirAll(filepath.Join(dir, "hmi"), 0o755); err != nil {
		t.Fatal(err)
	}
	lock := `{"name":"value","packages":{"node_modules/is":{"version":"1.0.0"},"node_modules/in":{"version":"1.0.0"},"node_modules/value":{"version":"1.0.0"}}}`
	for name, body := range map[string]string{"hmi/package-lock.json": lock, "hmi/package.json": lock, "hmi/other.json": `{"note":"value"}`, "hmi/readme.txt": "VAR\n  value : INT;\nEND_VAR\n"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A file over the cap, made sparse so the test writes nothing.
	big, err := os.Create(filepath.Join(dir, "huge.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(maxNameFile + 1); err != nil {
		t.Fatal(err)
	}
	big.Close()
	var read []string
	walkProject(dir, func(p string, size int64) { read = append(read, filepath.Base(p)) }, func(string) {})
	if !strings.Contains(strings.Join(read, " "), "huge.yaml") {
		t.Fatal("walkProject did not offer huge.yaml")
	}
	var warned []string
	env := canaryEnv(root, nil)
	env.warn = func(m string) { warned = append(warned, m) }
	names := reportNames(dir, "", env)
	if len(warned) != 1 || !strings.Contains(warned[0], "huge.yaml") {
		t.Errorf("warnings %q, want one naming huge.yaml", warned)
	}
	line := "error: the value is not in range"
	if got := problem.NewScrubber(names).Text(line); got != line {
		t.Errorf("%q scrubs to %q: a lockfile's or a JSON's ordinary strings were declared", line, got)
	}
}
