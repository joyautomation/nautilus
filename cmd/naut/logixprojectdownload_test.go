package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
)

// The download of a recorded project (naut logix deploy --download), on the
// fixture of logixdiff_split_test.go: every routine the project changed,
// imported over a copy of the controller's own project, built, read back,
// downloaded and verified.

// lineDownloader is lineController with a project to import into, build and
// download: an overwrite import replaces the routine and every context tag
// the partial names with the partial's own element, data and description
// included, and a context tag without data starts at its type's default (as
// measured on Echo, L1 2026-12-17).
type lineDownloader struct {
	*lineController
	sessions  map[string]string // session → the project it holds
	mode      string
	downloads int
	partials  []string // each partial imported, as sent
	// buildFail answers the build with this error.
	buildFail string
	// onCopy changes the copy after each import (Studio doing more than
	// the plan said).
	onCopy func(string) string
	// uploadErr answers an upload with this error.
	uploadErr string
	// From the idFrom-th identity read on, another controller answers.
	idFrom, ids int
	// importEvents are the events each partial import answers with.
	importEvents []map[string]any
	// downloadFail answers the download call with this error, after the
	// controller took onDownload's project.
	downloadFail string
	// onDownload changes what the controller holds after a download.
	onDownload func(string) string
	// failAfterDownload answers every upload after a download with an error.
	failAfterDownload bool
}

func newLineDownloader(t *testing.T, up string) *lineDownloader {
	t.Helper()
	d := &lineDownloader{lineController: newLineController(t, up), mode: "Run", sessions: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(srv.Close)
	d.url = srv.URL
	return d
}

func (d *lineDownloader) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	ok := func(data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data, "events": []any{}})
	}
	p := r.URL.Path
	d.mu.Lock()
	open := ""
	if m := sessionPathRe.FindStringSubmatch(p); m != nil {
		open = d.sessions[m[1]]
	}
	d.mu.Unlock()
	switch {
	case p == "/v1/sessions" && r.Method == http.MethodPost:
		d.mu.Lock()
		id := fmt.Sprintf("S%d", len(d.sessions)+1)
		d.sessions[id] = fmt.Sprint(body["project"])
		d.mu.Unlock()
		ok(map[string]any{"session": id, "project": body["project"]})
	case strings.HasSuffix(p, "/partial-import"):
		d.mu.Lock()
		partial := string(d.files[fmt.Sprint(body["file"])])
		d.partials = append(d.partials, partial)
		cp := overwriteImport(d.t, string(d.files[open]), partial)
		if d.onCopy != nil {
			cp = d.onCopy(cp)
		}
		d.files[open] = []byte(cp)
		evs := d.importEvents
		d.mu.Unlock()
		if evs != nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{}, "events": evs})
			return
		}
		ok(map[string]any{})
	case p == "/v1/list-identity" && d.idFrom > 0:
		d.mu.Lock()
		d.ids++
		if d.ids >= d.idFrom {
			d.serial = 0x0BADF00D
		}
		d.mu.Unlock()
		d.lineController.serve(w, r)
	case p == "/v1/upload-to-new" && d.failAfterDownload && d.downloads > 0:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false,"error":{"kind":"operation_failed","message":"the connection dropped"},"events":[]}`))
	case p == "/v1/upload-to-new" && d.uploadErr != "":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(d.uploadErr))
	case strings.HasSuffix(p, "/save"):
		ok(map[string]any{})
	case strings.HasSuffix(p, "/build"):
		if d.buildFail != "" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(d.buildFail))
			return
		}
		ok(map[string]any{"elapsedMs": 5})
	case strings.HasSuffix(p, "/mode"):
		d.mu.Lock()
		if r.Method == http.MethodPost {
			d.mode = fmt.Sprint(body["mode"])
		}
		m := d.mode
		d.mu.Unlock()
		ok(map[string]any{"mode": m})
	case strings.HasSuffix(p, "/download"):
		d.mu.Lock()
		d.running = string(d.files[open])
		if d.onDownload != nil {
			d.running = d.onDownload(d.running)
		}
		d.counter, d.downloads, d.mode = 0, d.downloads+1, "Program"
		fail := d.downloadFail
		d.mu.Unlock()
		if fail != "" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(fail))
			return
		}
		ok(map[string]any{})
	default:
		d.lineController.serve(w, r)
	}
}

var (
	sessionPathRe = regexp.MustCompile(`^/v1/sessions/([^/]+)/`)
	ovTagsRe      = regexp.MustCompile(`(?s)<Tags[^>]*>(.*?)</Tags>`)
	ovTagRe       = regexp.MustCompile(`(?s)<Tag Name="([^"]+)"[^>]*?(?:/>|>.*?</Tag>)`)
)

// overwriteImport is Studio's overwrite import of a routine partial into a
// project.
func overwriteImport(t *testing.T, doc, partial string) string {
	t.Helper()
	strip := func(s string) string { return lineUseRe.ReplaceAllString(s, "") }
	at := strings.Index(partial, "<Programs")
	prog := regexp.MustCompile(`<Program\b[^>]*\sName="([^"]+)"`).FindStringSubmatch(partial[at:])[1]
	rt := regexp.MustCompile(`(?s)<Routine Use="Target" Name="([^"]+)".*?</Routine>`).FindStringSubmatch(partial)
	if rt == nil {
		t.Fatalf("the partial has no target routine:\n%s", partial)
	}
	var ctl, own []string
	if m := ovTagsRe.FindStringSubmatch(partial[:at]); m != nil {
		ctl = ovTagRe.FindAllString(m[1], -1)
	}
	if m := ovTagsRe.FindStringSubmatch(partial[at:]); m != nil {
		own = ovTagRe.FindAllString(m[1], -1)
	}
	upsert := func(region string, tags []string) string {
		if len(tags) == 0 {
			return region
		}
		loc := ovTagsRe.FindStringSubmatchIndex(region)
		if loc == nil {
			t.Fatalf("the project has no tag list for %v", tags)
		}
		inner := region[loc[2]:loc[3]]
		for _, tg := range tags {
			tg = strip(tg)
			name := ovTagRe.FindStringSubmatch(tg)[1]
			one := regexp.MustCompile(`(?s)<Tag Name="(?i:` + regexp.QuoteMeta(name) + `)"[^>]*?(?:/>|>.*?</Tag>)`)
			if one.MatchString(inner) {
				inner = one.ReplaceAllLiteralString(inner, tg)
			} else {
				inner += tg + "\n"
			}
		}
		return region[:loc[2]] + inner + region[loc[3]:]
	}
	dp := strings.Index(doc, "<Programs")
	doc = upsert(doc[:dp], ctl) + doc[dp:]
	dp = strings.Index(doc, "<Programs")
	pm := regexp.MustCompile(`(?s)<Program\b[^>]*\sName="(?i:` + regexp.QuoteMeta(prog) + `)"[^>]*>.*?</Program>`).FindStringIndex(doc[dp:])
	if pm == nil {
		t.Fatalf("no program %s", prog)
	}
	pr := doc[dp+pm[0] : dp+pm[1]]
	rs := strings.Index(pr, "<Routines")
	pr = upsert(pr[:rs], own) + pr[rs:]
	el := strip(rt[0])
	one := regexp.MustCompile(`(?s)<Routine\b[^>]*\sName="(?i:` + regexp.QuoteMeta(rt[1]) + `)".*?</Routine>`)
	if one.MatchString(pr) {
		pr = one.ReplaceAllLiteralString(pr, el)
	} else {
		pr = strings.Replace(pr, "</Routines>", el+"\n</Routines>", 1)
	}
	return doc[:dp+pm[0]] + pr + doc[dp+pm[1]:]
}

// downloadProject is lineProject whose manifest also lets a download
// confirmed by flags go.
func downloadProject(t *testing.T, up string) string {
	t.Helper()
	proj := lineProject(t, up)
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		return strings.Replace(s, "    writes: allowed\n", "    writes: allowed\n    downloads: allowed\n", 1)
	})
	return proj
}

func (d *lineDownloader) deploy(proj string, args ...string) (stdout, stderr string, code int) {
	d.t.Helper()
	d.t.Setenv("NAUTILUS_LOGIXD_URL", "")
	stdout = captureStdout(d.t, func() int {
		stderr, code = captureStderr(d.t, func() int {
			return runLogixDeploy(append(append([]string{"--agent", d.url}, args...), proj))
		})
		return code
	})
	return stdout, stderr, code
}

var planTokenRe = regexp.MustCompile(`--confirm (\S+) --plan ([0-9a-f]+)`)

// plan is `naut logix deploy --download` without --yes: the plan, and the
// command that confirms it.
func (d *lineDownloader) plan(proj string, args ...string) (name, token, out string) {
	d.t.Helper()
	stdout, stderr, code := d.deploy(proj, append([]string{"--download"}, args...)...)
	m := planTokenRe.FindStringSubmatch(stderr)
	if code != 2 || m == nil {
		d.t.Fatalf("the plan: exit %d, no confirming command:\n%s%s", code, stdout, stderr)
	}
	return m[1], m[2], stdout + stderr
}

// confirm downloads the plan.
func (d *lineDownloader) confirm(proj, name, token string, args ...string) (stdout, stderr string, code int) {
	d.t.Helper()
	return d.deploy(proj, append([]string{"--download", "--yes", "--program-mode", "--confirm", name, "--plan", token}, args...)...)
}

// setShared writes a value into program tag Shared, in both forms, as the
// plant does between the plan and its confirmation.
func setShared(t *testing.T, doc string, v int) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)(<Tag Name="Shared".*?<Data Format="L5K">\s*<!\[CDATA\[)[^\]]*(\]\]>.*?<DataValue [^>]*Value=")[^"]*(")`)
	if !re.MatchString(doc) {
		t.Fatalf("no Shared with data:\n%s", doc)
	}
	return re.ReplaceAllString(doc, fmt.Sprintf("${1}16#%04x${2}16#%04x${3}", v, v))
}

// Two routines and a moved call go, onto the controller's own project: every
// other routine, tag and value stays as at the upload, a value written
// between the plan and its confirmation included, and the base is settled
// for what was sent and nothing else.
func TestLogixDownloadProjectSendsTheChangedRoutines(t *testing.T) {
	up := splitUpload(t)
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	editProject(t, proj, "nautilus.yaml", "at: { sheet: 1, x: 80, y: 40 }", "at: { sheet: 1, x: 90, y: 40 }")
	// Manual sorts after the main routine, which still goes last.
	editFile(t, filepath.Join(proj, "Line_Manual.ld"), func(s string) string { return strings.Replace(s, "( Lamp )", "( Flag )", 1) })
	was := baseOf(t, proj)
	name, token, out := d.plan(proj)
	if strings.Contains(out, "Tag values are kept where the tag is unchanged") {
		t.Errorf("the plan promises the one-routine download's values:\n%s", out)
	}
	wantAll(t, out, "Every tag goes back to its value at the upload the confirming command takes", "routines to replace:", "  Line/Ladder", "  Line/Calc", "  Line/MainRoutine", "  Line/Manual",
		"built on the controller's own project, uploaded at", "EVERY tag goes back to its value at that upload",
		"NOT CHECKED: whether forces are enabled")
	if d.downloads != 0 || len(d.partials) != 4 {
		t.Fatalf("the plan: %d download(s), %d import(s) into the copy", d.downloads, len(d.partials))
	}
	d.running = setShared(t, d.running, 77)
	d.partials = nil
	stdout, stderr, code := d.confirm(proj, name, token)
	if code != 0 || d.downloads != 1 {
		t.Fatalf("exit %d, %d download(s):\n%s%s", code, d.downloads, stdout, stderr)
	}
	wantAll(t, stdout, "download done and verified", "what the download sent is settled")
	if len(d.partials) != 4 || !strings.Contains(d.partials[3], `Routine Use="Target" Name="MainRoutine"`) {
		t.Errorf("want 4 imports, the main routine last: %d", len(d.partials))
	}
	for _, pt := range d.partials {
		if strings.Contains(pt, "<AddOnInstructionDefinition") {
			t.Errorf("a partial carries a definition:\n%s", pt)
		}
	}
	running := []byte(d.running)
	for _, r := range []struct{ routine, has string }{{"Ladder", "GE("}, {"Calc", "2000"}, {"MainRoutine", `X="90"`}, {"Manual", "OTE(Flag)"}} {
		if _, el := routineEl(t, running, r.routine); !strings.Contains(el, r.has) {
			t.Errorf("routine %s lacks %s:\n%s", r.routine, r.has, el)
		}
	}
	raw, _ := os.ReadFile(up)
	for _, r := range []string{"Logic"} {
		_, now := routineEl(t, running, r)
		if _, then := routineEl(t, raw, r); now != then {
			t.Errorf("routine %s changed:\n%s", r, now)
		}
	}
	if !strings.Contains(d.running, "16#004d") || !strings.Contains(d.running, "<![CDATA[Scan count]]>") {
		t.Errorf("Shared lost the value written before the download, or its description:\n%s", d.running)
	}
	now := baseOf(t, proj)
	for k, v := range was.Routines {
		changed := k == "Line/Ladder" || k == "Line/Calc" || k == "Line/MainRoutine" || k == "Line/Manual"
		if same := now.Routines[k] == v; same == changed {
			t.Errorf("base entry %s: unchanged %v", k, same)
		}
	}
	if out, stderr, code := d.deploy(proj, "--download"); code != 0 || !strings.Contains(out, "nothing to download") {
		t.Errorf("after it: exit %d:\n%s%s", code, out, stderr)
	}
	if _, err := deploy.ReadBase(proj); err != nil {
		t.Error(err)
	}
}

// Each refusal sends nothing, and says why by name.
func TestLogixDownloadProjectRefusals(t *testing.T) {
	up := splitUpload(t)
	ladder := func(t *testing.T, proj string) { editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(") }
	for name, c := range map[string]struct {
		setup func(*testing.T, string)
		f     func(*lineDownloader)
		args  []string
		code  int
		says  []string
	}{
		"no plan token": {setup: ladder, args: []string{"--yes", "--program-mode", "--confirm", "Mini"},
			code: 1, says: []string{"download refused, nothing sent: plan first", "--plan"}},
		"counters unreadable": {setup: ladder, f: func(d *lineDownloader) { d.reads, d.signalErr = 0, errors.New("no answer at the host") },
			code: 2, says: []string{"the controller's change counters cannot be read (", "no answer at the host", "to see a change made on the controller since its upload"}},
		"another serial": {setup: func(t *testing.T, proj string) {
			ladder(t, proj)
			editProject(t, proj, "nautilus.yaml", "    downloads: allowed\n", "    downloads: allowed\n    serial: 16#0000_1234\n")
		}, code: 2, says: []string{"target.logix.serial pins 16#0000_1234"}},
		"another controller during the plan": {setup: ladder, f: func(d *lineDownloader) { d.idFrom = 2 },
			code: 2, says: []string{"change counters cannot be read for the controller at the comm path", "16#0BAD_F00D"}},
		"reset values":    {setup: ladder, args: []string{"--reset-values"}, code: 2, says: []string{"--reset-values: such a download keeps every value"}},
		"a routine named": {setup: ladder, args: []string{"--routine", "Line/Ladder"}, code: 2, says: []string{"--routine goes with --online or its preview"}},
		"empty controller": {setup: ladder, f: func(d *lineDownloader) {
			d.uploadErr = `{"ok":false,"error":{"kind":"operation_failed","message":"RxE_NOT_FOUND - no project"},"events":[]}`
		}, code: 2, says: []string{"holds no project"}},
		"build refused": {setup: ladder, f: func(d *lineDownloader) {
			d.buildFail = `{"ok":false,"error":{"kind":"operation_failed","message":"RxCMP_E_OPERAND_TAGNOTFOUND - Referenced tag is undefined."},"events":[]}`
		}, code: 2, says: []string{"Logix does not build the controller's project with routine(s) Line/Ladder imported into it", "RxCMP_E_OPERAND_TAGNOTFOUND"}},
		"a new tag no routine names": {setup: func(t *testing.T, proj string) {
			ladder(t, proj)
			editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string {
				return s + "- { name: Line_Extra, role: input, type: DINT, logix: { program: \"Line\" } }\n"
			})
		}, code: 2, says: []string{"new tag Line.Extra: no routine this download sends names it"}},
		"a program changed on the controller": {setup: ladder, f: func(d *lineDownloader) {
			if !strings.Contains(d.running, `MainRoutineName="MainRoutine" Disabled="false"`) {
				d.t.Fatal("the fixture changed")
			}
			d.running = strings.Replace(d.running, `MainRoutineName="MainRoutine" Disabled="false"`, `MainRoutineName="MainRoutine" Disabled="true"`, 1)
		}, code: 2, says: []string{"program Line: ", "since the import"}},
		"read back": {setup: ladder, f: func(d *lineDownloader) {
			d.onCopy = func(s string) string {
				return strings.Replace(s, "<Description>\n<![CDATA[Scan count]]>\n</Description>", "", 1)
			}
		}, code: 2, says: []string{"This download would be refused", "Line.Shared"}},
	} {
		t.Run(name, func(t *testing.T) {
			proj := downloadProject(t, up)
			d := newLineDownloader(t, up)
			c.setup(t, proj)
			if c.f != nil {
				c.f(d)
			}
			was, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName))
			out, stderr, code := d.deploy(proj, append([]string{"--download"}, c.args...)...)
			if code != c.code || d.downloads != 0 {
				t.Errorf("exit %d (want %d), %d download(s):\n%s%s", code, c.code, d.downloads, out, stderr)
			}
			wantAll(t, out+stderr, c.says...)
			if name == "no plan token" && d.uploads != 0 {
				t.Errorf("%d upload(s) before a refusal that needs none", d.uploads)
			}
			// The one-file download's advice is not this download's.
			for _, no := range []string{"Tag values are kept where the tag is unchanged", "--reset-values resets them all", "Once the plan can be worked out"} {
				if strings.Contains(out+stderr, no) {
					t.Errorf("it says %q:\n%s", no, stderr)
				}
			}
			if now, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName)); !bytes.Equal(now, was) {
				t.Errorf("the base changed:\n%s", now)
			}
		})
	}
}

// The confirming run plans again from its own upload: a source changed since
// the plan was shown is another plan, and nothing is sent.
func TestLogixDownloadProjectPlanAgain(t *testing.T) {
	up := splitUpload(t)
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	name, token, _ := d.plan(proj)
	editProject(t, proj, "Line_Calc.st", "2000", "3000")
	out, stderr, code := d.confirm(proj, name, token)
	if code == 0 || d.downloads != 0 {
		t.Fatalf("exit %d, %d download(s):\n%s%s", code, d.downloads, out, stderr)
	}
	wantAll(t, stderr, "the controller changed since the plan you confirmed", "review the new plan and confirm again")
}

// Without a base nobody can tell who changed a routine: the download needs
// it named, and the confirming command repeats the name.
func TestLogixDownloadProjectWithoutABase(t *testing.T) {
	up := splitUpload(t)
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	if err := os.Remove(filepath.Join(proj, deploy.BaseName)); err != nil {
		t.Fatal(err)
	}
	if out, stderr, code := d.deploy(proj, "--download"); code != 2 || len(d.partials) != 0 || !strings.Contains(out+stderr, "Line/Ladder") || planTokenRe.MatchString(stderr) {
		t.Fatalf("unnamed: exit %d, %d import(s):\n%s%s", code, len(d.partials), out, stderr)
	}
	name, token, out := d.plan(proj, "--overwrite", "Line/Ladder")
	wantAll(t, out, "--overwrite Line/Ladder --confirm "+name)
	if stdout, stderr, code := d.confirm(proj, name, token, "--overwrite", "Line/Ladder"); code != 0 || d.downloads != 1 {
		t.Fatalf("named: exit %d, %d download(s):\n%s%s", code, d.downloads, stdout, stderr)
	}
	if b := baseOf(t, proj); b == nil || b.Routines["Line/Ladder"].Controller == "" {
		t.Errorf("the base after it: %+v", b)
	}
}

// A preset alone needs a download, and no routine changes: the routine that
// names the timer goes again as the controller has it, carrying the timer's
// new preset and every other value as at the upload.
func TestLogixDownloadProjectAPresetAlone(t *testing.T) {
	up := splitUpload(t)
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editProject(t, proj, "Line_Ladder.ld", "PT := T#5S", "PT := T#7S")
	name, token, out := d.plan(proj)
	wantAll(t, out, "settings to change:", "Line.T1.PRE", "5000 → 7000", "routine Line/Ladder goes again as the controller has it, to carry the setting of Line.T1")
	if stdout, stderr, code := d.confirm(proj, name, token); code != 0 || d.downloads != 1 {
		t.Fatalf("exit %d, %d download(s):\n%s%s", code, d.downloads, stdout, stderr)
	}
	raw, _ := os.ReadFile(up)
	if _, then := routineEl(t, raw, "Ladder"); !strings.Contains(d.running, then) {
		t.Errorf("routine Ladder changed")
	}
	if !regexp.MustCompile(`(?s)<Tag Name="T1".*?Name="PRE" DataType="DINT" Radix="Decimal" Value="7000"`).MatchString(d.running) {
		t.Errorf("T1.PRE is not 7000:\n%s", d.running)
	}
	if b := baseOf(t, proj); b.Settings["Line.T1.PRE"] != "7000" {
		t.Errorf("base settings: %v", b.Settings)
	}
	if out, stderr, code := d.deploy(proj, "--download"); code != 0 || !strings.Contains(out, "nothing to download") {
		t.Errorf("after it: exit %d:\n%s%s", code, out, stderr)
	}
}

// The serial is read for the plan and again right before the download: a
// comm path that reaches another controller by then gets nothing.
func TestLogixDownloadProjectAnotherControllerBeforeTheDownload(t *testing.T) {
	up := splitUpload(t)
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	name, token, _ := d.plan(proj)
	d.ids, d.idFrom = 0, 3 // the counters' read, the plan's, then the one before the download
	out, stderr, code := d.confirm(proj, name, token)
	if code == 0 || d.downloads != 0 {
		t.Fatalf("exit %d, %d download(s):\n%s%s", code, d.downloads, out, stderr)
	}
	wantAll(t, stderr, "it was planned on controller 16#00C0_FFEE, and the comm path reaches 16#0BAD_F00D now")
}

// The definitions no program uses (#1962) judge a download: kept and equal
// they are the same, and what a write of the whole project refuses of them
// refuses the download too, by name.
func TestLogixDownloadProjectKeptDefinitions(t *testing.T) {
	up := splitAOIUpload(t)
	orig := readText(t, defsUpload)
	editFile(t, up, func(s string) string {
		types := "<DataTypes>\n" + element(t, orig, "BatchPlan") + "\n" + element(t, orig, "StepData") + "\n</DataTypes>\n"
		s = strings.Replace(s, "<DataTypes/>\n", types, 1)
		return strings.Replace(s, "</AddOnInstructionDefinitions>", element(t, orig, "BatchTotal")+"\n</AddOnInstructionDefinitions>", 1)
	})
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	out, stderr, _ := d.deploy(proj, "--download")
	out += stderr
	if strings.Contains(out, "BatchTotal") {
		t.Errorf("a kept definition equal to the controller's is named:\n%s", out)
	}
	// What a write of the whole project refuses of them refuses the
	// download, by name (#1962): neither copy is known to be the answer.
	lib := filepath.Join(proj, "lib", "BatchTotal.ld")
	keep := readText(t, lib)
	editOnce(t, lib, "Total + 1.0", "Total + 2.0")
	d.partials = nil
	out, stderr, code := d.deploy(proj, "--download")
	if code == 0 || planTokenRe.MatchString(stderr) || len(d.partials) != 0 {
		t.Fatalf("edited while unused: exit %d, %d import(s):\n%s%s", code, len(d.partials), out, stderr)
	}
	wantAll(t, out+stderr, "download refused, nothing sent", "aoi BatchTotal: BatchTotal is used by no program and its source was edited since the import")
	if err := os.WriteFile(lib, []byte(keep), 0o644); err != nil {
		t.Fatal(err)
	}
	editOnce(t, filepath.Join(proj, "definitions.L5X"), "Total + 1.0", "Total + 3.0")
	d.partials = nil
	out, stderr, code = d.deploy(proj, "--download")
	if code == 0 || planTokenRe.MatchString(stderr) || len(d.partials) != 0 {
		t.Fatalf("its file edited: exit %d, %d import(s):\n%s%s", code, len(d.partials), out, stderr)
	}
	wantAll(t, out+stderr, "definitions.L5X is not the file naut logix import wrote") // naut check, before any upload
}

// A kept definition built on one the project now sends with another shape
// (its stored data may not fit) refuses the download too, by name.
func TestLogixDownloadProjectKeptDefinitionBuiltOnAReshapedOne(t *testing.T) {
	up := splitAOIUpload(t)
	watch := strings.ReplaceAll(element(t, readText(t, defsUpload), "LevelWatch"), "Scaler(Inner,Value)GT(Inner.Out,50.0)", "Pulse(Inner,High)XIC(Inner.Q)")
	watch = strings.ReplaceAll(watch, "Scaler", "Pulse")
	watch = strings.Replace(watch, "[1,0.00000000e+000,0.00000000e+000,2.00000000e+000]", "[1]", 1)
	watch = regexp.MustCompile(`<DataValueMember Name="(Raw|Out)" DataType="REAL" Radix="Float" Value="0.0"/>`).ReplaceAllStringFunc(watch, func(m string) string {
		return map[bool]string{true: `<DataValueMember Name="Go" DataType="BOOL" Value="0"/>`, false: `<DataValueMember Name="Q" DataType="BOOL" Value="0"/>`}[strings.Contains(m, "Raw")]
	})
	editFile(t, up, func(s string) string {
		return strings.Replace(s, "</AddOnInstructionDefinitions>", watch+"\n</AddOnInstructionDefinitions>", 1)
	})
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	if _, _, out := d.plan(proj); strings.Contains(out, "LevelWatch") {
		t.Fatalf("refused, or named, with Pulse as it was:\n%s", out)
	}
	editOnce(t, filepath.Join(proj, "lib", "Pulse.ld"), "END_VAR", "    Spare : REAL;\nEND_VAR")
	d.partials = nil
	out, stderr, code := d.deploy(proj, "--download")
	if code == 0 || planTokenRe.MatchString(stderr) || len(d.partials) != 0 {
		t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(d.partials), out, stderr)
	}
	wantAll(t, out+stderr, "download refused, nothing sent", "LevelWatch goes back as the controller had it, and is built on Pulse, which the project now sends with another shape")
}

// A routine that names an alias tag is refused by name, with the true
// reason: what an overwrite import does to an alias is not measured yet.
func TestLogixDownloadProjectAliasRefused(t *testing.T) {
	up := splitUpload(t)
	editFile(t, up, func(s string) string {
		run := regexp.MustCompile(`(?s)<Tag Name="Run" [^>]*>.*?</Tag>`).FindString(s)
		if run == "" {
			t.Fatal("no tag Run in the fixture")
		}
		s = strings.Replace(s, run, run+"\n"+`<Tag Name="RunA" TagType="Alias" AliasFor="Run" Radix="Decimal" ExternalAccess="Read/Write"/>`, 1)
		return strings.Replace(s, "XIC(Run)OTE(Lamp);", "XIC(RunA)OTE(Lamp);", 1)
	})
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editFile(t, filepath.Join(proj, "Line_Manual.ld"), func(s string) string { return strings.Replace(s, "( Lamp )", "( Flag )", 1) })
	out, stderr, code := d.deploy(proj, "--download")
	if code != 2 || planTokenRe.MatchString(stderr) || len(d.partials) != 0 {
		t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(d.partials), out, stderr)
	}
	wantAll(t, out+stderr, "download refused, nothing sent", "alias tag RunA: routine Line/Manual names it, and what an overwrite import does to an alias is not measured yet, so such a routine is not downloaded; change it in Studio")
	if strings.Contains(stderr, "online edit") {
		t.Errorf("the refusal advises an online edit of it, which is not measured either:\n%s", stderr)
	}
	if strings.Contains(stderr, "carries no data") {
		t.Errorf("the refusal gives the wrong reason:\n%s", stderr)
	}
}

// The read-back compares the whole built copy with the controller's own
// project: anything the import changed that the plan does not send refuses
// the download, by name (L1: an import replaces a definition silently).
func TestLogixDownloadProjectReadBackRefusesByName(t *testing.T) {
	up := splitAOIUpload(t)
	orig := readText(t, defsUpload)
	editFile(t, up, func(s string) string {
		types := "<DataTypes>\n" + element(t, orig, "BatchPlan") + "\n" + element(t, orig, "StepData") + "\n</DataTypes>\n"
		return strings.Replace(s, "<DataTypes/>\n", types, 1)
	})
	for name, c := range map[string]struct{ old, new, says string }{
		"a routine not sent":     {"Pulse(Beat2,Run)OTE(Lamp);", "Pulse(Beat2,Run)OTE(Flag);", "routine Line/Manual"},
		"a definition":           {"XIC(Go)OTE(Q);", "XIO(Go)OTE(Q);", "Pulse"},
		"a type":                 {`<Member Name="Count" DataType="DINT" Dimension="0" Radix="Decimal"`, `<Member Name="Count" DataType="DINT" Dimension="0" Radix="Hex"`, "BatchPlan.Count"},
		"a module":               {`ParentModPortId="1" Inhibited="false"`, `ParentModPortId="1" Inhibited="true"`, "module Local"},
		"a task":                 {`Type="CONTINUOUS" Priority="10"`, `Type="CONTINUOUS" Priority="11"`, "task MainTask"},
		"a program":              {`MainRoutineName="MainRoutine" Disabled="false"`, `MainRoutineName="MainRoutine" Disabled="true"`, "program Line"},
		"a tag's data":           {"", "", "Line.Shared"},
		"a tag's decorated data": {"", "decorated", "Line.Shared"},
	} {
		t.Run(name, func(t *testing.T) {
			proj := downloadProject(t, up)
			d := newLineDownloader(t, up)
			editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
			d.onCopy = func(s string) string {
				// Not t.Fatal: this runs in the stand-in's handler.
				if c.new == "decorated" {
					return regexp.MustCompile(`(<Tag Name="Shared"[^>]*>(?s:.*?)<DataValue [^>]*Value=")[^"]*`).ReplaceAllString(s, "${1}99")
				}
				if c.old == "" {
					return regexp.MustCompile(`(<Tag Name="Shared"[^>]*>(?s:.*?)<Data Format="L5K">\s*<!\[CDATA\[)[^\]]*`).ReplaceAllString(s, "${1}99")
				}
				if !strings.Contains(s, c.old) {
					t.Errorf("the copy has no %q", c.old)
				}
				return strings.Replace(s, c.old, c.new, 1)
			}
			out, stderr, code := d.deploy(proj, "--download")
			if code != 2 || planTokenRe.MatchString(stderr) {
				t.Fatalf("exit %d:\n%s%s", code, out, stderr)
			}
			wantAll(t, out+stderr, "differs from the controller's outside the plan", c.says)
		})
	}
}

// A download in doubt, or one the controller does not hold as planned,
// leaves logix-base.json alone and says what to look at; so does a partial
// import whose log reports a problem, before anything is sent.
func TestLogixDownloadProjectInDoubtLeavesTheBase(t *testing.T) {
	up := splitUpload(t)
	const check = "`naut logix deploy --download` without --yes uploads it, plans again and sends nothing"
	for name, c := range map[string]struct {
		f    func(*lineDownloader)
		says []string
	}{
		"the download call fails": {func(d *lineDownloader) {
			d.downloadFail = `{"ok":false,"error":{"kind":"operation_failed","message":"the connection dropped"},"events":[]}`
		}, []string{"download: OUTCOME UNKNOWN", "the connection dropped", check}},
		"the upload after it fails": {func(d *lineDownloader) { d.failAfterDownload = true },
			[]string{"verify: OUTCOME UNKNOWN", "the connection dropped", check}},
		"the controller holds something else": {func(d *lineDownloader) {
			d.onDownload = func(s string) string {
				return strings.Replace(s, `ParentModPortId="1" Inhibited="false"`, `ParentModPortId="1" Inhibited="true"`, 1)
			}
		}, []string{"verify: OUTCOME UNKNOWN", "module Local", check}},
	} {
		t.Run(name, func(t *testing.T) {
			proj := downloadProject(t, up)
			d := newLineDownloader(t, up)
			editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
			nm, token, _ := d.plan(proj)
			was, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName))
			c.f(d)
			out, stderr, code := d.confirm(proj, nm, token)
			if code == 0 || d.downloads != 1 {
				t.Fatalf("exit %d, %d download(s):\n%s%s", code, d.downloads, out, stderr)
			}
			wantAll(t, out+stderr, c.says...)
			if now, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName)); !bytes.Equal(now, was) {
				t.Errorf("the base changed:\n%s", now)
			}
		})
	}
	t.Run("an import whose log reports a problem", func(t *testing.T) {
		proj := downloadProject(t, up)
		d := newLineDownloader(t, up)
		editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
		d.importEvents = []map[string]any{{"severity": "info", "message": "ImportLog <Exception Severity=\"Error\">Data for 'Shared' will not be imported</Exception>"}}
		out, stderr, code := d.deploy(proj, "--download")
		if code != 2 || planTokenRe.MatchString(stderr) || d.downloads != 0 {
			t.Fatalf("exit %d:\n%s%s", code, out, stderr)
		}
		wantAll(t, out+stderr, "Studio did not take the data of Shared")
	})
}

// An unreadable logix-base.json refuses the download before any upload: a
// base nobody can read is never written over.
func TestLogixDownloadProjectUnreadableBase(t *testing.T) {
	up := splitUpload(t)
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	base := filepath.Join(proj, deploy.BaseName)
	if err := os.WriteFile(base, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, stderr, code := d.deploy(proj, "--download", "--yes", "--program-mode", "--confirm", "Mini", "--plan", "0123456789abcdef")
	if code == 0 || d.downloads != 0 || len(d.partials) != 0 || d.uploads != 0 {
		t.Fatalf("exit %d, %d download(s), %d upload(s):\n%s%s", code, d.downloads, d.uploads, out, stderr)
	}
	wantAll(t, out+stderr, deploy.BaseName)
	if now, _ := os.ReadFile(base); string(now) != "{not json" {
		t.Errorf("the base was written over:\n%s", now)
	}
}
