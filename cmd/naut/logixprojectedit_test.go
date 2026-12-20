package main

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
)

// An online edit of a recorded project (naut logix deploy --online), on
// the fixture of logixdiff_split_test.go: program Line with ladder, ST and
// FBD routines and a generated main routine.

// lineController is a logixd in front of a controller that runs a whole
// project: an import replaces the one routine it names and nothing else.
type lineController struct {
	t       *testing.T
	url     string
	mu      sync.Mutex
	running string
	files   map[string][]byte
	imports []string // the partials imported, as sent
	counter uint16   // the controller's first change counter
	// signalErr fails the counters' read once reads more have answered.
	signalErr error
	reads     int
	// onOnline runs when the edit's session has gone online: after the
	// upload, before the counters are read again.
	onOnline func(*lineController)
	// onImport changes what the controller holds after an import.
	onImport func(string) string
	// failImport answers the import with this error, nothing imported.
	failImport  string
	applyAnyway bool // and it goes in all the same
	tagsAnyway  bool // and its new tags are made all the same
	// uploads counts; failUpload fails the one of that number.
	uploads, failUpload int
	// onUpload runs when an upload is asked for, before it is made.
	onUpload func()
	// serial answers ListIdentity in place of the counters' own.
	serial uint32
}

const lineCommPath = `EmulateEthernet\192.0.2.1`

func newLineController(t *testing.T, upload string) *lineController {
	t.Helper()
	raw, err := os.ReadFile(upload)
	if err != nil {
		t.Fatal(err)
	}
	f := &lineController{t: t, running: string(raw), files: map[string][]byte{}, counter: 5, reads: 1 << 30}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	old := sessionSignal
	t.Cleanup(func() { sessionSignal = old })
	sessionSignal = func(p *logixProject) func(context.Context) (deploy.Signal, error) {
		if p.host == "" {
			return nil
		}
		return func(context.Context) (deploy.Signal, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.reads--; f.reads < 0 {
				return deploy.Signal{}, f.signalErr
			}
			return deploy.Signal{Vendor: 1, Serial: 0x00C0FFEE, Counters: fmt.Sprintf("050001000000%02x%02x02000000", byte(f.counter), byte(f.counter>>8))}, nil
		}
	}
	return f
}

func (f *lineController) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	ok := func(data any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data, "events": []any{}})
	}
	if name, is := strings.CutPrefix(r.URL.Path, "/v1/files/"); is {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodPut {
			f.files[name], _ = io.ReadAll(r.Body)
			ok(map[string]any{"path": name})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(f.files[name])
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch {
	case strings.HasSuffix(r.URL.Path, "/online"):
		if f.onOnline != nil {
			f.onOnline(f)
		}
		ok(map[string]any{"connected": "Online"})
		return
	case r.URL.Path == "/v1/upload-to-new" && f.onUpload != nil:
		f.onUpload()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/v1/health":
		ok(map[string]any{"service": "logixd", "checksPlan": true})
	case r.URL.Path == "/v1/upload-to-new":
		if f.uploads++; f.uploads == f.failUpload {
			_, _ = w.Write([]byte(`{"ok":false,"error":{"kind":"operation_failed","message":"no route to the controller"},"events":[]}`))
			return
		}
		f.files[body["output"].(string)] = []byte(f.running)
		ok(map[string]any{})
	case r.URL.Path == "/v1/convert":
		out := body["output"].(string)
		f.files[out] = f.files[body["input"].(string)]
		ok(map[string]any{"output": out})
	case r.URL.Path == "/v1/sessions" && r.Method == http.MethodPost:
		ok(map[string]any{"session": "S1", "project": body["project"]})
	case r.URL.Path == "/v1/list-identity":
		ok(map[string]any{"answered": true, "reply": base64.StdEncoding.EncodeToString(listIdentityReply(288, cmp.Or(f.serial, 0x00C0FFEE), "Emulate 5580 Controller"))})
	case strings.HasSuffix(r.URL.Path, "/mode"):
		ok(map[string]any{"mode": "Run"})
	case strings.HasSuffix(r.URL.Path, "/import-rungs"), strings.HasSuffix(r.URL.Path, "/partial-import-with-target"):
		if f.failImport != "" {
			if f.applyAnyway {
				f.take(string(f.files[body["file"].(string)]), body)
			}
			if pm := lineProgramRe.FindStringSubmatch(body["xpath"].(string)); f.tagsAnyway && pm != nil {
				f.makeTags(string(f.files[body["file"].(string)]), pm[1])
			}
			_, _ = w.Write([]byte(f.failImport))
			return
		}
		f.take(string(f.files[body["file"].(string)]), body)
		ok(map[string]any{"replaceCount": body["replaceCount"], "onlineOption": body["onlineOption"]})
	case strings.HasSuffix(r.URL.Path, "/comm-path"), strings.HasSuffix(r.URL.Path, "/offline"), r.Method == http.MethodDelete:
		ok(map[string]any{})
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
	}
}

var (
	lineRoutineRe = regexp.MustCompile(`(?s)<Routine [^>]*?Name="([^"]+)"[^>]*>.*?</Routine>`)
	lineUseRe     = regexp.MustCompile(` Use="(Target|Context)"`)
	lineProgramRe = regexp.MustCompile(`Program\[@Name='([^']+)'\]`)
)

// take is the controller's side of an online import.
func (f *lineController) take(partial string, body map[string]any) {
	f.imports = append(f.imports, partial)
	f.counter += 2
	at := strings.Index(partial, "<Programs")
	m := lineRoutineRe.FindStringSubmatch(partial[at:])
	el, name := lineUseRe.ReplaceAllString(m[0], ""), m[1]
	// The program the request names: another may have a routine of the name.
	pm := lineProgramRe.FindStringSubmatch(body["xpath"].(string))
	if pm == nil {
		f.t.Errorf("the import names no program: %v", body)
		return
	}
	from := strings.Index(f.running, `<Program Name="`+pm[1]+`"`)
	if from < 0 {
		f.t.Errorf("import into program %s, which the controller lacks", pm[1])
		return
	}
	prog := f.running[from:]
	prog = prog[:strings.Index(prog, "</Program>")]
	re := regexp.MustCompile(`(?s)<Routine Name="` + name + `".*?</Routine>`)
	old := re.FindString(prog)
	if old == "" {
		f.t.Errorf("import of %s, which program %s lacks", name, pm[1])
		return
	}
	if n, rungs := body["replaceCount"]; rungs {
		if have := strings.Count(old, "<Rung "); int(n.(float64)) != have {
			f.t.Errorf("the import replaces %v rungs of %d", n, have)
		}
		// The rungs alone go in: the routine around them stays.
		content := regexp.MustCompile(`(?s)<RLLContent.*</RLLContent>`)
		el = content.ReplaceAllLiteralString(old, lineUseRe.ReplaceAllString(content.FindString(m[0]), ""))
	}
	f.running = f.running[:from] + strings.Replace(f.running[from:], old, el, 1)
	f.makeTags(partial, pm[1])
	if f.onImport != nil {
		f.running = f.onImport(f.running)
	}
}

var (
	lineProgTagsRe = regexp.MustCompile(`(?s)<Program [^>]*>\s*<Tags[^>]*>(.*?)</Tags>`)
	lineTagRe      = regexp.MustCompile(`(?s)<Tag Name="([^"]+)"[^>]*?(?:/>|>.*?</Tag>)`)
)

// makeTags is what the import makes: each tag of the partial's program that
// the controller's program lacks, as the partial gives it.
func (f *lineController) makeTags(partial, prog string) {
	m := lineProgTagsRe.FindStringSubmatch(partial)
	if m == nil {
		return
	}
	from := strings.Index(f.running, `<Program Name="`+prog+`"`)
	end := from + strings.Index(f.running[from:], "</Program>")
	tags := lineProgTagsRe.FindStringSubmatchIndex(f.running[from:end])
	for _, t := range lineTagRe.FindAllStringSubmatch(m[1], -1) {
		if tags == nil || strings.Contains(f.running[from+tags[2]:from+tags[3]], `<Tag Name="`+t[1]+`"`) {
			continue
		}
		at := from + tags[3]
		f.running = f.running[:at] + t[0] + "\n" + f.running[at:]
		tags[3] += len(t[0]) + 1
	}
}

// lineProject imports the upload and lets nautilus edit the controller.
func lineProject(t *testing.T, up string) string {
	t.Helper()
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		out := strings.Replace(s, "\n  logix:\n", "\n  logix:\n    comm-path: "+lineCommPath+"\n    host: 192.0.2.1\n    writes: allowed\n", 1)
		if out == s {
			t.Fatalf("no target.logix in:\n%s", s)
		}
		return out + "\naudit:\n  path: " + filepath.Join(proj, "journal") + "\n"
	})
	return proj
}

func (f *lineController) edit(proj string, more ...string) (stdout, stderr string, code int) {
	f.t.Helper()
	f.t.Setenv("NAUTILUS_LOGIXD_URL", "")
	stdout = captureStdout(f.t, func() int {
		stderr, code = captureStderr(f.t, func() int {
			return runLogixDeploy(append(append([]string{"--online", "--agent", f.url}, more...), proj))
		})
		return code
	})
	return stdout, stderr, code
}

// save is what the controller holds, as an uploaded file.
func (f *lineController) save(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(p, []byte(f.running), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func baseOf(t *testing.T, proj string) *deploy.Base {
	t.Helper()
	b, err := deploy.ReadBase(proj)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// One changed routine of each language goes, alone, and is settled in the
// base: the next edit finds nothing to send, and a change made to it in
// Studio afterwards is told apart again.
func TestLogixOnlineProjectSendsOneRoutine(t *testing.T) {
	up := splitUpload(t)
	raw, _ := os.ReadFile(up)
	for name, c := range map[string]struct {
		file, from, to, routine, has string
	}{
		"ladder": {"Line_Ladder.ld", "GT(", "GE(", "Ladder", "GE("},
		"ST":     {"Line_Calc.st", "1000", "2000", "Calc", "2000"},
		"FBD":    {"Line_Logic.fbd", "Flag", "Lamp", "Logic", `Operand="Lamp"`},
	} {
		t.Run(name, func(t *testing.T) {
			proj := lineProject(t, up)
			f := newLineController(t, up)
			editFile(t, filepath.Join(proj, c.file), func(s string) string { return strings.ReplaceAll(s, c.from, c.to) })
			was := baseOf(t, proj)
			out, stderr, code := f.edit(proj)
			if code != 0 || len(f.imports) != 1 {
				t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			wantAll(t, out, "routines to replace:\n  Line/"+c.routine+"\n", "online edit done and verified")
			rest, el := routineEl(t, []byte(f.running), c.routine)
			if wasRest, _ := routineEl(t, raw, c.routine); rest != wasRest || !strings.Contains(el, c.has) {
				t.Errorf("want routine %s changed, and nothing else:\n%s", c.routine, f.running)
			}
			if strings.Contains(f.imports[0], "<Data ") {
				t.Errorf("the edit carries data:\n%s", f.imports[0])
			}
			now := baseOf(t, proj)
			for k, v := range was.Routines {
				if same := now.Routines[k] == v; same == (k == "Line/"+c.routine) {
					t.Errorf("base entry %s: unchanged %v", k, same)
				}
			}
			if es := journalOf(t, filepath.Join(proj, "journal")); len(es) != 2 || es[1].Result != "ok" {
				t.Errorf("journal: %+v", es)
			}
			if out, stderr, code := f.edit(proj); code != 0 || len(f.imports) != 1 || !strings.Contains(out, "nothing to send") {
				t.Errorf("a second edit: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
		})
	}
}

// The ruling's table: who changed a routine decides, and what is not sent is
// listed with its reason. Nothing but a verified edit changes the base.
func TestLogixOnlineProjectTable(t *testing.T) {
	up := splitUpload(t)
	ladder := func(t *testing.T, proj string) { editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(") }
	calc := func(t *testing.T, proj string) { editProject(t, proj, "Line_Calc.st", "1000", "2000") }
	preset := func(t *testing.T, proj string) { editProject(t, proj, "Line_Ladder.ld", "PT := T#5S", "PT := T#7S") }
	noBase := func(t *testing.T, proj string) { _ = os.Remove(filepath.Join(proj, deploy.BaseName)) }
	newTag := func(t *testing.T, proj string) {
		editProject(t, proj, "Line_Calc.st", "END_VAR", "END_VAR\nVAR\n  Extra : DINT;\nEND_VAR")
		editProject(t, proj, "Line_Calc.st", "1000", "Extra")
	}
	// asInt makes the new tag a type the online allowlist still leaves out.
	asInt := func(t *testing.T, proj string) {
		editProject(t, proj, "Line_Calc.st", "Extra : DINT;", "Extra : INT;")
	}
	newInit := func(t *testing.T, proj string) {
		editProject(t, proj, "Line_Calc.st", "Extra : DINT;", "Extra : DINT := 500;")
	}
	newArray := func(t *testing.T, proj string) {
		editProject(t, proj, "Line_Calc.st", "Extra : DINT;", "Extra : ARRAY[0..1] OF DINT;")
		editProject(t, proj, "Line_Calc.st", "> Extra", "> Extra[0]")
	}
	// inBase rewrites the project's base as JSON, by key.
	inBase := func(change func(map[string]any)) func(*testing.T, string) {
		return func(t *testing.T, proj string) {
			editFile(t, filepath.Join(proj, deploy.BaseName), func(s string) string {
				var b map[string]any
				if err := json.Unmarshal([]byte(s), &b); err != nil {
					t.Fatal(err)
				}
				change(b)
				out, _ := json.Marshal(b)
				return string(out)
			})
		}
	}
	sentBefore := inBase(func(b map[string]any) { b["sentTags"] = []string{"Line.Extra"} })
	noTagRecord := inBase(func(b map[string]any) { delete(b, "controllerTags"); delete(b, "controllerRoutines") })
	// measured opens the online allowlist for a DINT of an ST routine.
	measured := func(t *testing.T, _ string) {
		old := onlineNewTags
		onlineNewTags = map[string]bool{"DINT/ST": true}
		t.Cleanup(func() { onlineNewTags = old })
	}
	dispatcher := func(t *testing.T, proj string) {
		a := "  - program: Line_Ladder.ld\n    scan: 10ms # continuous task MainTask in the export\n"
		b := "  - program: Line_Calc.st\n    scan: 10ms # continuous task MainTask in the export\n"
		editProject(t, proj, "nautilus.yaml", a+b, b+a)
	}
	incomplete := func(t *testing.T, proj string) {
		editProject(t, proj, "Line_Manual.ld", "END_LD", "  // not imported (TND: x): TND();\nEND_LD")
	}
	calcTheirs := controllerEdit(t, up, "3000")
	ladderTheirs := editUpload(t, up, "GT(Shared,3)", "GT(Shared,9)")
	tuned := editUpload(t, editUpload(t, up, `[0,5000,0]`, `[0,6000,0]`), `Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="6000"`)
	// A tag no routine names.
	unused := func(t *testing.T, proj string) {
		editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string {
			return s + "- { name: Extra, role: state, type: DINT }\n"
		})
	}
	// hides: Line/Ladder names a new program tag Count, of the controller's
	// tag's name; Line/Calc, not sent, renders the same text, its file now
	// meaning the program's tag.
	hides := func(t *testing.T, proj string) {
		editProject(t, proj, "tags/logix.yaml", "- { name: Run,", "- { name: Line_Count, role: input, type: DINT, init: 1, logix: { program: \"Line\" } }\n- { name: Run,")
		editProject(t, proj, "Line_Ladder.ld", "    Run         : BOOL;\n", "    Run         : BOOL;\n    Line_Count : DINT;\n")
		editProject(t, proj, "Line_Ladder.ld", "END_LD", "\n  RUNG r2\n    Run GT(Line_Count, 3) ( Lamp )\nEND_LD")
		editProject(t, proj, "Line_Calc.st", "    Count : DINT;\nEND_VAR", "    Line_Count : DINT;\nEND_VAR")
		editProject(t, proj, "Line_Calc.st", "\nCount := Line_Shared;", "\nLine_Count := Line_Shared;")
	}
	noL5K := editUpload(t, up, "<Data Format=\"L5K\">\n<![CDATA[[0,5000,0]]]>\n</Data>\n", "")
	noValue := editUpload(t, up, `<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"/>`+"\n", "")
	type edits []func(*testing.T, string)
	for _, c := range []struct {
		name   string
		setup  edits
		upload string
		more   []string
		code   int
		sent   string // the routine sent, "" for none
		made   string // the tag the edit made, with its value
		says   []string
	}{
		{name: "two changed, none named", setup: edits{ladder, calc}, upload: up, code: 1, says: []string{"the project changed 2 routines", "Line/Ladder", "Line/Calc"}},
		{name: "two changed, one named", setup: edits{ladder, calc}, upload: up, more: []string{"--routine", "line/calc"}, sent: "Calc", says: []string{"NOT sent", "routine Line/Ladder\n      changed in the project"}},
		{name: "the other changed on both sides", setup: edits{ladder, calc}, upload: ladderTheirs, more: []string{"--routine", "Line/Calc"}, sent: "Calc", says: []string{"routine Line/Ladder\n      was changed in the project and on the controller ("}},
		{name: "the other changed on both sides, none named", setup: edits{ladder, calc}, upload: ladderTheirs, code: 1, says: []string{"routine Line/Ladder was changed in the project and on the controller"}},
		{name: "the other changed on the controller", setup: edits{calc}, upload: ladderTheirs, sent: "Calc", says: []string{"routine Line/Ladder\n      changed on the controller since the import"}},
		{name: "changed on the controller, named", upload: calcTheirs, more: []string{"--routine", "Line/Calc"}, code: 1, says: []string{"nothing sent: routine Line/Calc", "changed on the controller since the import: import it again"}},
		{name: "changed on both sides", setup: edits{calc}, upload: calcTheirs, more: []string{"--routine", "Line/Calc"}, code: 1, says: []string{"online edit refused, nothing sent: routine Line/Calc was changed in the project and on the controller"}},
		{name: "changed on both sides, overwrite", setup: edits{calc}, upload: calcTheirs, more: []string{"--routine", "Line/Calc", "--overwrite", "Line/Calc"}, code: 1, says: []string{"overwrite Line/Calc: it changed on the controller"}},
		{name: "no base", setup: edits{calc, noBase}, upload: up, code: 1, says: []string{"no record of what the controller held", "--overwrite Line/Calc"}},
		{name: "no base, named for overwrite", setup: edits{calc, noBase}, upload: up, more: []string{"--overwrite", "Line/Calc"}, sent: "Calc", says: []string{"--overwrite Line/Calc: it replaces the controller's routine"}},
		{name: "no base, the other listed", setup: edits{ladder, calc, noBase}, upload: up, more: []string{"--routine", "Line/Calc", "--overwrite", "Line/Calc"}, sent: "Calc", says: []string{"routine Line/Ladder\n      differs, and this project has no record of what the controller held at the import"}},
		{name: "overwrite of another", setup: edits{ladder, calc}, upload: up, more: []string{"--routine", "Line/Calc", "--overwrite", "Line/Ladder"}, code: 1, says: []string{"overwrite Line/Ladder: this edit sends Line/Calc only"}},
		{name: "a new tag", setup: edits{newTag, asInt}, upload: up, more: []string{"--routine", "Line/Calc"}, code: 1, says: []string{"tag Line.Extra (INT): not on the controller, and this online edit does not make it", "an online edit does not make it (what the import makes of a new INT tag in an ST routine is not measured", "a download is needed"}},
		{name: "a new tag, measured", setup: edits{newTag, newInit, measured}, upload: up, more: []string{"--routine", "Line/Calc"}, sent: "Calc", made: `<Tag Name="Extra" TagType="Base" DataType="DINT"`, says: []string{"tags to add:\n  Line.Extra\n      DINT\n      made by this edit, := 500\n", "tag Line.Extra, made by this edit, holds 500, as sent\n", "done and verified"}},
		{name: "a new tag, measured, not named", setup: edits{newTag, measured}, upload: up, sent: "Calc", made: `<Tag Name="Extra" TagType="Base" DataType="DINT"`, says: []string{"made by this edit, := 0"}},
		{name: "a new array, measured", setup: edits{newTag, newArray, measured}, upload: up, more: []string{"--routine", "Line/Calc"}, code: 1, says: []string{"tag Line.Extra\n      not on the controller, and an online edit does not make it (it is an array)", "a download is needed"}},
		{name: "a new tag sent before, measured", setup: edits{newTag, measured, sentBefore}, upload: up, more: []string{"--routine", "Line/Calc"}, code: 1, says: []string{"tag Line.Extra\n      not on the controller\n      the last write held it too: if that was loaded, it was deleted on the controller since\n", "a download is needed"}},
		{name: "a new tag, measured, no record of the tags", setup: edits{newTag, measured, noTagRecord}, upload: up, more: []string{"--routine", "Line/Calc"}, code: 1, says: []string{"tag Line.Extra\n      not on the controller\n      this project has no record of the controller's tags at the import", "a download is needed"}},
		{name: "a new tag of another routine, measured", setup: edits{newTag, ladder, measured}, upload: up, more: []string{"--routine", "Line/Ladder"}, sent: "Ladder", says: []string{"tag Line.Extra\n      not on the controller\n"}},
		{name: "a new tag of another routine", setup: edits{newTag, ladder}, upload: up, more: []string{"--routine", "Line/Ladder"}, sent: "Ladder", says: []string{"tag Line.Extra\n      not on the controller"}},
		{name: "a new tag another routine reads the controller's of", setup: edits{hides}, upload: up, more: []string{"--routine", "Line/Ladder"}, code: 1, says: []string{"new tag Line.Count has the name of the controller's tag Count, and in program Line these mean the controller's: routine Line/Calc.", "give the new tag another name, or download"}},
		{name: "the main routine", setup: edits{dispatcher}, upload: up, code: 1, says: []string{"Line/MainRoutine is the main routine nautilus writes", "a download is needed"}},
		{name: "a preset alone", setup: edits{preset}, upload: up, code: 1, says: []string{"Line.T1.PRE: 5000 → 7000", "a download is needed"}},
		{name: "a preset with its routine", setup: edits{preset, ladder}, upload: up, code: 1, says: []string{"Line.T1.PRE: 5000 → 7000", "a download is needed"}},
		{name: "a preset of another routine", setup: edits{preset, calc}, upload: up, more: []string{"--routine", "Line/Calc"}, sent: "Calc", says: []string{"Line.T1.PRE\n      5000 on the controller, 7000 in the project: it stays with routine Line/Ladder"}},
		{name: "a preset of another routine, overwrite", setup: edits{preset, calc}, upload: up, more: []string{"--routine", "Line/Calc", "--overwrite", "Line.T1.PRE"}, code: 1, says: []string{"overwrite Line.T1.PRE: routine Line/Ladder states it, and this edit sends Line/Calc only"}},
		{name: "a preset no write could patch", setup: edits{preset}, upload: noL5K, more: []string{"--routine", "Line/Ladder"}, code: 1, says: []string{"Line.T1.PRE: 5000 → 7000", "a download is needed"}},
		{name: "a preset of another routine, no value in the upload", setup: edits{calc}, upload: noValue, more: []string{"--routine", "Line/Calc"}, sent: "Calc"},
		{name: "a new tag no routine names", setup: edits{unused, ladder}, upload: up, more: []string{"--routine", "Line/Ladder"}, sent: "Ladder", says: []string{"tag Extra\n      not on the controller"}},
		{name: "a preset tuned on the controller", setup: edits{ladder}, upload: tuned, sent: "Ladder", says: []string{"Line.T1.PRE\n      tuned on the controller, from 5000 to 6000: it keeps the controller's value"}},
		{name: "a preset changed on both sides", setup: edits{ladder, preset}, upload: tuned, code: 1, says: []string{"6000 on the controller, 7000 in the project"}},
		{name: "an incomplete import beside it", setup: edits{calc, incomplete}, upload: up, sent: "Calc", says: []string{"routine Line/Manual\n      the import did not carry it whole, so a change in the project is not sent either: "}},
		{name: "an incomplete import, named", setup: edits{calc, incomplete}, upload: up, more: []string{"--routine", "Line/Manual"}, code: 1, says: []string{"nothing sent: routine Line/Manual: the import did not carry it whole"}},
		{name: "an incomplete import, overwrite", setup: edits{calc, incomplete}, upload: up, more: []string{"--routine", "Line/Manual", "--overwrite", "Line/Manual"}, code: 1, says: []string{"overwrite Line/Manual: the import did not carry it whole, so it is never written"}},
		{name: "a routine the project lacks", upload: up, more: []string{"--routine", "Line/Calk"}, code: 2, says: []string{"the project records no routine of that name", "Line/Calc"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			for _, s := range c.setup {
				s(t, proj)
			}
			f := newLineController(t, c.upload)
			before, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName))
			out, stderr, code := f.edit(proj, c.more...)
			if code != c.code {
				t.Fatalf("exit %d, want %d:\n%s%s", code, c.code, out, stderr)
			}
			wantAll(t, out+stderr, c.says...)
			after, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName))
			if c.sent == "" {
				if len(f.imports) != 0 || string(before) != string(after) {
					t.Errorf("%d import(s), base changed %v: want neither", len(f.imports), string(before) != string(after))
				}
				return
			}
			raw, _ := os.ReadFile(c.upload)
			running := f.running
			if c.made != "" {
				el := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(c.made) + `.*?</Tag>\n`).FindString(running)
				if el == "" || !strings.Contains(f.imports[0], el) || !strings.Contains(el, "<Data ") {
					t.Errorf("want the controller to hold %s as the import gave it, data and all:\n%s", c.made, f.imports[0])
				}
				running = strings.Replace(running, el, "", 1)
				if b := baseOf(t, proj); len(b.SentTags) != 1 {
					t.Errorf("the base's sent tags: %v", b.SentTags)
				}
			}
			rest, _ := routineEl(t, []byte(running), c.sent)
			if was, _ := routineEl(t, raw, c.sent); rest != was || len(f.imports) != 1 {
				t.Errorf("%d import(s); want routine %s changed and nothing else:\n%s", len(f.imports), c.sent, f.running)
			}
			// Only the routine sent is settled: the rest reads as before.
			var old *deploy.Base
			if len(before) > 0 {
				old = deploy.NewBase()
				_ = json.Unmarshal(before, &struct {
					Routines *map[string]deploy.BaseRoutine
				}{&old.Routines})
			}
			for k, v := range baseOf(t, proj).Routines {
				if k != "Line/"+c.sent && (old == nil || old.Routines[k] != v) {
					t.Errorf("the base settles %s too", k)
				}
			}
		})
	}
}

// A made FBD block's input no wire drives is compared after the import, as the
// writer sends it (a math block's literal SourceB); one a wire drives is not.
func TestLogixOnlineProjectMadeBlockSettings(t *testing.T) {
	up := splitUpload(t)
	for _, c := range []struct {
		name, network string
		zero          bool // the import keeps SourceB at 0
		code          int
		says          string
	}{
		{"a literal input, dropped", "Count := REAL_TO_DINT(ADD(DINT_TO_REAL(Line_Shared), 5.0))", true, 1, "tag Line.ADD_01, made by this edit: SourceB 5 → 0 (sent → read), and no wire drives it"},
		{"a literal input, held", "Count := REAL_TO_DINT(ADD(DINT_TO_REAL(Line_Shared), 5.0))", false, 0, "tag Line.ADD_01, made by this edit: SourceA not compared, a wire drives it"},
		{"a wired preset", "NewF(IN := Run, PT := Line_Shared)", false, 0, "tag Line.NewF, made by this edit: PRE not compared, a wire drives it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			decl := "    Run  : BOOL;\n    Line_Shared : DINT;\n    Count : DINT;\n"
			if strings.HasPrefix(c.network, "NewF") {
				decl += "END_VAR\nVAR\n    NewF : TON;\n"
			}
			editProject(t, proj, "Line_Logic.fbd", "    Run  : BOOL;\n", decl)
			editProject(t, proj, "Line_Logic.fbd", "  Flag := Run\n", "  Flag := Run\n  NETWORK\n  "+c.network+"\n")
			f := newLineController(t, up)
			if c.zero {
				f.onImport = func(s string) string {
					return regexp.MustCompile(`(?s)(<Tag Name="ADD_01".*?Name="SourceB" DataType="REAL" Value=")5.0"`).ReplaceAllString(s, `${1}0.0"`)
				}
			}
			out, stderr, code := f.edit(proj)
			if code != c.code || len(f.imports) != 1 {
				t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			wantAll(t, out+stderr, c.says)
		})
	}
}

// A tag the edit made that does not hold what was sent, and that no routine
// writes, puts the edit in doubt: the base keeps the note of what was sent.
func TestLogixOnlineProjectMadeTagInDoubt(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	editProject(t, proj, "Line_Calc.st", "END_VAR", "END_VAR\nVAR\n  Extra : DINT := 500;\nEND_VAR")
	editProject(t, proj, "Line_Calc.st", "1000", "Extra")
	old := onlineNewTags
	onlineNewTags = map[string]bool{"DINT/ST": true}
	t.Cleanup(func() { onlineNewTags = old })
	f := newLineController(t, up)
	f.onImport = func(s string) string {
		return regexp.MustCompile(`(?s)(<Tag Name="Extra".*?)Value="500"`).ReplaceAllString(s, `${1}Value="0"`)
	}
	out, stderr, code := f.edit(proj)
	if code != 1 || len(f.imports) != 1 || strings.Contains(out, "done and verified") {
		t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	wantAll(t, stderr, "OUTCOME UNKNOWN", "tag Line.Extra, made by this edit, does not hold what was sent, and no routine writes it: 500 → 0",
		"A tag this edit makes that the controller does not hold then is not made online again: that needs a download")
	if b := baseOf(t, proj); b.Routines["Line/Calc"].Sent == nil || len(b.SentTags) != 1 {
		t.Errorf("the base lost the note of what was sent: %+v, %v", b.Routines["Line/Calc"], b.SentTags)
	}
}

// An import refused halfway: a tag it made stays noted as sent, so that the
// next plan takes it in; one it did not make leaves no note, as the routine
// does not. So does an edit stopped before the import.
func TestLogixOnlineProjectMadeTagRefused(t *testing.T) {
	up := splitUpload(t)
	const refused = `{"ok":false,"error":{"kind":"operation_failed","message":"the import was cancelled due to errors"},"events":[]}`
	for _, c := range []struct {
		name      string
		setup     func(*lineController)
		sentTags  int
		says, not string
	}{
		{"not made", func(f *lineController) { f.failImport = refused }, 0, "The import did not take", "made tag"},
		{"made", func(f *lineController) { f.failImport, f.tagsAnyway = refused, true }, 1, "It made tag Line.Extra all the same, which stays on the controller: nothing uses it until the edit goes", ""},
		{"stopped before", func(f *lineController) {
			f.onOnline = func(f *lineController) { f.mu.Lock(); f.counter += 2; f.mu.Unlock() }
		}, 0, "the controller was edited or downloaded to since its upload", "made tag"},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			editProject(t, proj, "Line_Calc.st", "END_VAR", "END_VAR\nVAR\n  Extra : DINT := 500;\nEND_VAR")
			editProject(t, proj, "Line_Calc.st", "1000", "Extra")
			old := onlineNewTags
			onlineNewTags = map[string]bool{"DINT/ST": true}
			t.Cleanup(func() { onlineNewTags = old })
			f := newLineController(t, up)
			c.setup(f)
			was := baseOf(t, proj)
			out, stderr, code := f.edit(proj)
			if code != 1 || len(f.imports) != 0 {
				t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			wantAll(t, stderr, c.says)
			if c.not != "" && strings.Contains(stderr, c.not) {
				t.Errorf("says %q:\n%s", c.not, stderr)
			}
			if made := strings.Contains(f.running, `<Tag Name="Extra"`); made != (c.sentTags == 1) {
				t.Errorf("the controller holds Extra: %v", made)
			}
			now := baseOf(t, proj)
			if len(now.SentTags) != c.sentTags || now.Routines["Line/Calc"] != was.Routines["Line/Calc"] {
				t.Errorf("the base's sent tags %v, Calc %+v (was %+v)", now.SentTags, now.Routines["Line/Calc"], was.Routines["Line/Calc"])
			}
		})
	}
}

// A refused import that made a timer all the same, its preset dropped: the
// next plan does not know who set the preset, and refuses it by name.
func TestLogixOnlineProjectMadeTagRefusedPresetDropped(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	editProject(t, proj, "Line_Ladder.ld", "    T1 : TON;\n", "    T1 : TON;\n    NewT : TON;\n")
	editProject(t, proj, "Line_Ladder.ld", "END_LD", "\n  RUNG r2\n    Run NewT:TON(PT := T#60S)\nEND_LD")
	f := newLineController(t, up)
	f.failImport, f.tagsAnyway = `{"ok":false,"error":{"kind":"operation_failed","message":"the import was cancelled due to errors"},"events":[]}`, true
	drop := regexp.MustCompile(`(?s)(<Tag Name="NewT".*?)\[0,60000,0\](.*?Name="PRE" DataType="DINT" Radix="Decimal" Value=")60000`)
	f.onUpload = func() { f.running = drop.ReplaceAllString(f.running, "${1}[0,0,0]${2}0") }
	if out, stderr, code := f.edit(proj); code != 1 || !strings.Contains(stderr, "It made tag Line.NewT all the same") {
		t.Fatalf("exit %d:\n%s%s", code, out, stderr)
	}
	f.failImport, f.tagsAnyway, f.onUpload = "", false, nil
	out, stderr, code := f.edit(proj)
	if code != 1 || len(f.imports) != 0 {
		t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	wantAll(t, stderr, "online edit refused, nothing sent: Line.NewT.PRE is 0 on the controller and 60000 in the project, and which of them changed it is not known")
}

// An edit that made a tag, taken back in Studio: the tag stays on the
// controller, the next plan makes nothing and takes the tag in as the
// controller's, so that a delete of it later reads as one.
func TestLogixOnlineProjectMadeTagTakenBack(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	editProject(t, proj, "Line_Calc.st", "END_VAR", "END_VAR\nVAR\n  Extra : DINT := 500;\nEND_VAR")
	editProject(t, proj, "Line_Calc.st", "1000", "Extra")
	old := onlineNewTags
	onlineNewTags = map[string]bool{"DINT/ST": true}
	t.Cleanup(func() { onlineNewTags = old })
	f := newLineController(t, up)
	if out, stderr, code := f.edit(proj); code != 0 {
		t.Fatalf("exit %d:\n%s%s", code, out, stderr)
	}
	_, was := routineEl(t, []byte(readText(t, up)), "Calc")
	_, now := routineEl(t, []byte(f.running), "Calc")
	f.running, f.counter = strings.Replace(f.running, now, was, 1), f.counter+2
	out, stderr, code := f.edit(proj)
	if code != 0 || len(f.imports) != 1 || strings.Contains(out, "tags to add") || !strings.Contains(f.running, `<Tag Name="Extra"`) {
		t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	wantAll(t, out, "routine Line/Calc\n      changed on the controller since the import")
	if b := baseOf(t, proj); len(b.SentTags) != 0 || b.Had == nil || !slices.Contains(b.Had.Tags, "Line.Extra") {
		t.Errorf("the base: sent tags %v, had %+v", b.SentTags, b.Had)
	}
}

// No type goes in the online allowlist without a passed run on a controller:
// these passed on Echo (2026-12-20).
func TestLogixOnlineNewTagsMeasuredOnly(t *testing.T) {
	want := map[string]bool{"DINT/RLL": true, "TIMER/RLL": true, "COUNTER/RLL": true, "BOOL/RLL": true, "SINT/RLL": true, "INT/RLL": true, "REAL/RLL": true, "LREAL/RLL": true,
		"DINT/ST": true, "BOOL/ST": true, "REAL/ST": true,
		"BOOL/FBD": true, "REAL/FBD": true, "FBD_TIMER/FBD": true, "FBD_MATH/FBD": true, "FBD_COMPARE/FBD": true, "SELECT/FBD": true, "FBD_ONESHOT/FBD": true,
		"FBD_BOOLEAN_AND/FBD": true, "FBD_BOOLEAN_OR/FBD": true, "FBD_BOOLEAN_XOR/FBD": true, "FBD_BOOLEAN_NOT/FBD": true,
		"DOMINANT_SET/FBD": true, "DOMINANT_RESET/FBD": true}
	if !reflect.DeepEqual(onlineNewTags, want) {
		t.Errorf("an online edit makes new tags of %v: each needs its Echo row first", onlineNewTags)
	}
}

// Logix gives a tag it makes OpcUaAccess="None" (Echo, 2026-12-20): a made
// tag that holds what was sent gives no warning for it. Another value of it
// puts the edit in doubt.
func TestLogixOnlineMadeTagLogixOwn(t *testing.T) {
	up := splitUpload(t)
	for _, c := range []struct {
		name, attr string
		code       int
	}{
		{"as Logix makes it", ` OpcUaAccess="None"`, 0},
		{"without it", "", 0},
		{"another value", ` OpcUaAccess="ReadOnly"`, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := onlineNewTags
			onlineNewTags = map[string]bool{"DINT/ST": true}
			t.Cleanup(func() { onlineNewTags = old })
			proj := lineProject(t, up)
			editProject(t, proj, "Line_Calc.st", "END_VAR", "END_VAR\nVAR\n  Extra : DINT := 500;\nEND_VAR")
			editProject(t, proj, "Line_Calc.st", "1000", "Extra")
			f := newLineController(t, up)
			f.onImport = func(s string) string {
				return strings.Replace(s, `<Tag Name="Extra" `, `<Tag Name="Extra"`+c.attr+` `, 1)
			}
			out, stderr, code := f.edit(proj, "--routine", "Line/Calc")
			if code != c.code || len(f.imports) != 1 || !strings.Contains(f.running, `<Tag Name="Extra"`+c.attr+` `) || strings.Contains(out+stderr, "only in its text") {
				t.Fatalf("exit %d, want %d, %d import(s):\n%s%s", code, c.code, len(f.imports), out, stderr)
			}
			if c.code == 0 {
				wantAll(t, out, "tag Line.Extra, made by this edit, holds 500, as sent", "done and verified")
			} else {
				wantAll(t, stderr, "OUTCOME UNKNOWN", `tag Line.Extra: differs in parts this comparison does not examine: upload <Tag Constant="false" DataType="DINT" ExternalAccess="Read/Write" OpcUaAccess="ReadOnly`)
			}
		})
	}
}

// The types measured on Echo go as they are allowed in naut: a ladder timer
// and counter, and an FBD block's backing tag, each with its preset in its
// data alone, and no setting to change besides.
func TestLogixOnlineProjectMadeTagsMeasured(t *testing.T) {
	up := splitUpload(t)
	for _, c := range []struct {
		name, file, from, to, routine, tag string
		says                               []string
	}{
		{"a ladder timer", "Line_Ladder.ld", "    T1 : TON;\n", "    T1 : TON;\n    NewT : TON;\n", "Ladder", "NewT",
			[]string{"Line.NewT\n      TIMER\n      made by this edit, := PRE 60000\n", "tag Line.NewT, made by this edit: sent PRE 60000, reads PRE 60000; not compared, routine Line/Ladder writes it"}},
		{"a ladder counter", "Line_Ladder.ld", "    T1 : TON;\n", "    T1 : TON;\n    NewC : CTU;\n", "Ladder", "NewC",
			[]string{"Line.NewC\n      COUNTER\n      made by this edit, := PRE 7\n", "not compared, routine Line/Ladder writes it"}},
		{"an FBD timer", "Line_Logic.fbd", "END_VAR\nFBD", "END_VAR\nVAR\n    NewF : TON := (PT := T#60S);\nEND_VAR\nFBD", "Logic", "NewF",
			[]string{"Line.NewF\n      FBD_TIMER\n      made by this edit, := ", "PRE 60000", "not compared, routine Line/Logic writes it"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			editProject(t, proj, c.file, c.from, c.to)
			switch c.tag {
			case "NewT":
				editProject(t, proj, c.file, "END_LD", "\n  RUNG r2\n    Run NewT:TON(PT := T#60S)\n\n  RUNG r3\n    NewT.Q ( Lamp )\nEND_LD")
			case "NewC":
				editProject(t, proj, c.file, "END_LD", "\n  RUNG r2\n    Run NewC:CTU(PV := 7)\nEND_LD")
			case "NewF":
				editProject(t, proj, c.file, "  Flag := Run\n", "  Flag := Run\n  NETWORK\n  NewF(IN := Run)\n")
			}
			f := newLineController(t, up)
			out, stderr, code := f.edit(proj)
			if code != 0 || len(f.imports) != 1 || strings.Contains(out, "settings to change") {
				t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			wantAll(t, out, append(c.says, "done and verified")...)
			el := regexp.MustCompile(`(?s)<Tag Name="` + c.tag + `".*?</Tag>`).FindString(f.running)
			if !strings.Contains(f.imports[0], el) || !strings.Contains(el, "<Data ") {
				t.Errorf("the controller's %s is not the import's, data and all:\n%s", c.tag, f.imports[0])
			}
			if strings.Contains(f.imports[0], c.tag+",6") || strings.Contains(f.imports[0], c.tag+",7") {
				t.Errorf("a rung states the preset in its text too:\n%s", f.imports[0])
			}
		})
	}
}

// A preset two routines state, changed in both, is the sent routine's too,
// whichever of them the project lists first: it needs a download.
func TestLogixOnlineProjectAPresetTwoRoutinesState(t *testing.T) {
	up := editUpload(t, splitUpload(t), "XIC(Run)OTE(Lamp);", "XIC(Run)TON(T1,?,?);")
	for _, routine := range []string{"Line/Ladder", "Line/Manual"} {
		proj := lineProject(t, up)
		f := newLineController(t, up)
		for _, file := range []string{"Line_Ladder.ld", "Line_Manual.ld"} {
			editProject(t, proj, file, "PT := T#5S", "PT := T#7S")
		}
		editProject(t, proj, "tags/logix.yaml", "PT: 5000", "PT: 7000")
		out, stderr, code := f.edit(proj, "--routine", routine)
		if code != 1 || len(f.imports) != 0 {
			t.Errorf("%s: exit %d, %d import(s):\n%s%s", routine, code, len(f.imports), out, stderr)
		}
		wantAll(t, out+stderr, "Line.T1.PRE: 5000 → 7000", "a download is needed")
	}
}

// --routine and --overwrite choose among a recorded project's routines. A
// deploy that has none to choose from says so, instead of dropping the word,
// and so does a download, which sends every routine the project changed.
func TestLogixOnlineProjectFlagsElsewhere(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	f := newLineController(t, up)
	const why = "--routine and --overwrite go with a project that records its Logix programs"
	args := []string{"--download", "--agent", f.url, "--routine", "Line/Calc", proj}
	var code int
	stderr, _ := captureStderr(t, func() int {
		captureStdout(t, func() int { code = runLogixDeploy(args); return code })
		return code
	})
	if code != 2 || !strings.Contains(stderr, "--routine goes with --online or its preview: a download sends every routine the project changed") || len(f.files) != 0 {
		t.Errorf("--routine with --download: exit %d, %d file(s) sent:\n%s", code, len(f.files), stderr)
	}
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		return regexp.MustCompile(`(?s)    # One Logix program per entry.*?\n\n`).ReplaceAllString(s, "\n")
	})
	if _, stderr, code := f.edit(proj, "--routine", "Line/Calc"); code != 2 || !strings.Contains(stderr, why) || len(f.imports) != 0 {
		t.Errorf("a project that records none: exit %d, %d import(s):\n%s", code, len(f.imports), stderr)
	}
}

// The change counters guard the minute between the upload and the import:
// moved, unreadable or absent, nothing is sent.
func TestLogixOnlineProjectRefusesAControllerThatMoved(t *testing.T) {
	up := splitUpload(t)
	for _, c := range []struct {
		name  string
		setup func(*testing.T, *lineController, string)
		says  string
	}{
		{"an edit from Studio in between", func(_ *testing.T, f *lineController, _ string) {
			f.onOnline = func(f *lineController) { f.mu.Lock(); f.counter += 2; f.mu.Unlock() }
		}, "the controller was edited or downloaded to since its upload"},
		{"counters that do not read", func(_ *testing.T, f *lineController, _ string) { f.reads, f.signalErr = 0, errors.New("timeout") }, "cannot be checked (the change counters could not be read (timeout))"},
		{"counters that do not read again", func(_ *testing.T, f *lineController, _ string) { f.reads, f.signalErr = 1, errors.New("timeout") }, "could not be read again before the online edit (timeout)"},
		{"no host", func(t *testing.T, _ *lineController, proj string) {
			editProject(t, proj, "nautilus.yaml", "    host: 192.0.2.1\n", "")
		}, "target.logix.host is not set"},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			editProject(t, proj, "Line_Calc.st", "1000", "2000")
			f := newLineController(t, up)
			c.setup(t, f, proj)
			before, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName))
			out, stderr, code := f.edit(proj)
			if code != 1 || len(f.imports) != 0 {
				t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			wantAll(t, strings.ToLower(stderr), c.says, "nothing sent")
			if strings.Contains(stderr, "the import did not take") {
				t.Errorf("no import was made, and it says:\n%s", stderr)
			}
			if after, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName)); string(after) != string(before) {
				t.Error("the base changed")
			}
		})
	}
}

// A controller that holds anything but the upload with the one routine
// replaced is in doubt, and the base is left as it was.
func TestLogixOnlineProjectVerifiesTheWholeController(t *testing.T) {
	up := splitUpload(t)
	for name, change := range map[string][2]string{
		"another routine moved":   {"GT(Shared,3)", "GT(Shared,9)"},
		"the routine not as sent": {"2000", "2001"},
		"a tag retyped":           {`<Tag Name="Spare" TagType="Base" DataType="BOOL"`, `<Tag Name="Spare" TagType="Base" DataType="SINT"`},
	} {
		t.Run(name, func(t *testing.T) {
			proj := lineProject(t, up)
			editProject(t, proj, "Line_Calc.st", "1000", "2000")
			f := newLineController(t, up)
			f.onImport = func(s string) string {
				if !strings.Contains(s, change[0]) {
					t.Errorf("the controller lacks %q", change[0])
				}
				return strings.Replace(s, change[0], change[1], 1)
			}
			before := baseOf(t, proj)
			out, stderr, code := f.edit(proj)
			if code != 1 || len(f.imports) != 1 || strings.Contains(out, "done and verified") {
				t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			// The base holds what it held, and the note that Calc was sent.
			after := baseOf(t, proj)
			e := after.Routines["Line/Calc"]
			if e.Sent == nil {
				t.Error("no note of what was sent")
			}
			e.Sent = nil
			after.Routines["Line/Calc"] = e
			if !reflect.DeepEqual(before, after) {
				t.Errorf("an edit that did not verify is settled in the base:\n%+v\n%+v", before, after)
			}
			if es := journalOf(t, filepath.Join(proj, "journal")); len(es) != 2 || es[1].Result != "unknown" {
				t.Errorf("journal: %+v", es)
			}
		})
	}
}

// What the project does not say about a routine that goes in whole, its
// description and how an FBD is drawn, stays as the controller has it, and
// the verify finds nothing left out.
func TestLogixOnlineProjectKeepsWhatTheProjectDoesNotSay(t *testing.T) {
	up := splitUpload(t)
	desc := "<Description>\n<![CDATA[Who to call]]>\n</Description>\n"
	for _, r := range []string{`Name="Calc" Type="ST"`, `Name="Logic" Type="FBD"`, `Name="Ladder" Type="RLL"`} {
		up = editUpload(t, up, "<Routine "+r+">\n", "<Routine "+r+">\n"+desc)
	}
	up = editUpload(t, up, `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">`, `<FBDContent SheetSize="Legal - 8.5 x 14 in" SheetOrientation="Portrait">`)
	up = editUpload(t, up, `<IRef ID="0" X="100" Y="100" Operand="Run" HideDesc="false"/>`, `<IRef ID="0" X="100" Y="100" Operand="Run" HideDesc="true"/>`)
	for name, c := range map[string]struct {
		edit func(*testing.T, string)
		has  []string
	}{
		"Calc":   {func(t *testing.T, p string) { editProject(t, p, "Line_Calc.st", "1000", "2000") }, nil},
		"Logic":  {changeLogic, []string{`SheetSize="Legal - 8.5 x 14 in" SheetOrientation="Portrait"`, `Operand="Run" HideDesc="true"`, `Operand="Lamp" HideDesc="false"`}},
		"Ladder": {func(t *testing.T, p string) { editProject(t, p, "Line_Ladder.ld", "GT(", "GE(") }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			proj := lineProject(t, up)
			c.edit(t, proj)
			f := newLineController(t, up)
			out, stderr, code := f.edit(proj)
			if code != 0 || strings.Contains(stderr, "not carried by an online edit") {
				t.Fatalf("exit %d:\n%s%s", code, out, stderr)
			}
			_, el := routineEl(t, []byte(f.running), name)
			wantAll(t, el, append(c.has, strings.TrimSpace(desc))...)
			if out, stderr, code := f.edit(proj); code != 0 || len(f.imports) != 1 || !strings.Contains(out, "nothing to send") {
				t.Errorf("again: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
		})
	}
}

// After a verified edit the controller's side is what the edit left there:
// the version from before it, put back in Studio, is a change made there.
func TestLogixOnlineProjectThenPutBackInStudio(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	f := newLineController(t, up)
	raw := f.running
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	if out, stderr, code := f.edit(proj); code != 0 {
		t.Fatalf("exit %d:\n%s%s", code, out, stderr)
	}
	f.running = raw
	out, stderr, code := f.edit(proj, "--routine", "Line/Calc")
	if code != 1 || len(f.imports) != 1 || !strings.Contains(stderr, "changed on the controller since the import") {
		t.Errorf("exit %d, %d import(s): Studio's change must stay:\n%s%s", code, len(f.imports), out, stderr)
	}
	editProject(t, proj, "Line_Calc.st", "2000", "4000")
	out, stderr, code = f.edit(proj)
	if code != 1 || len(f.imports) != 1 || !strings.Contains(stderr, "was changed in the project and on the controller") {
		t.Errorf("exit %d, %d import(s): both changed it:\n%s%s", code, len(f.imports), out, stderr)
	}
}

// A routine the comparison cannot judge is listed and holds up no other.
func TestLogixOnlineProjectLeavesWhatItCannotCompare(t *testing.T) {
	up := withConnector(t, splitUpload(t))
	proj := lineProject(t, up)
	changeLogic(t, proj)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	f := newLineController(t, up)
	_, logic := routineEl(t, []byte(f.running), "Logic")
	out, stderr, code := f.edit(proj)
	if _, now := routineEl(t, []byte(f.running), "Logic"); code != 0 || len(f.imports) != 1 || now != logic {
		t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	wantAll(t, out, "routine Line/Logic\n      cannot be compared, so a change in the project is not sent either")
	out, stderr, code = f.edit(proj, "--routine", "Line/Logic")
	if code != 1 || len(f.imports) != 1 || !strings.Contains(stderr, "nothing sent: routine Line/Logic: cannot be compared") {
		t.Errorf("named: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
}

// A MESSAGE's parameter is no online edit's to change, nor is another
// controller the one the project names.
func TestLogixOnlineProjectRefusesBeforeItSends(t *testing.T) {
	up := editUpload(t, splitUpload(t), "</Tags>\n<Programs", strings.ReplaceAll(unsentMessages, "Buf[0]", "Count")+"</Tags>\n<Programs")
	for _, c := range []struct{ name, file, from, to, says string }{
		{"a message's parameter", filepath.Join("tags", "logix.yaml"), `CacheConnections=\"true\"`, `CacheConnections=\"false\"`, "tag RdMsg"},
		{"another controller", "nautilus.yaml", "    writes: allowed\n", "    writes: allowed\n    serial: 16#00C0_FFEF\n", "16#00C0_FFE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			editProject(t, proj, "Line_Calc.st", "1000", "2000")
			editProject(t, proj, c.file, c.from, c.to)
			f := newLineController(t, up)
			out, stderr, code := f.edit(proj)
			if code != 1 || len(f.imports) != 0 {
				t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			wantAll(t, stderr, c.says)
		})
	}
}

// A base that is there and does not read may say that the controller changed
// the very routine: nothing is sent, whatever is named.
func TestLogixOnlineProjectWithABaseThatDoesNotRead(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	path := filepath.Join(proj, deploy.BaseName)
	bad := "<<<<<<< ours\n" + readText(t, path)
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	f := newLineController(t, up)
	for _, more := range [][]string{nil, {"--overwrite", "Line/Calc"}} {
		out, stderr, code := f.edit(proj, more...)
		if code != 2 || f.uploads != 0 || readText(t, path) != bad || !strings.Contains(stderr, "an online edit needs to know what it says, so nothing is sent") {
			t.Errorf("%v: exit %d, %d upload(s):\n%s%s", more, code, f.uploads, out, stderr)
		}
	}
	// The preview says the same, not that the edit would go.
	if out, stderr, code := f.preview(proj); code != 2 || strings.Contains(out, "would send") || !strings.Contains(stderr, "needs to know what it says") {
		t.Errorf("the preview: exit %d:\n%s%s", code, out, stderr)
	}
}

// The base is written before the import: one that cannot be sends nothing.
// An edit that went is never reported as failed because the base cannot be
// written after it: it is verified, and what the project now does not know
// is said.
func TestLogixOnlineProjectWithABaseItCannotWrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes everywhere")
	}
	up := splitUpload(t)
	lock := func(proj string) {
		t.Cleanup(func() { _ = os.Chmod(proj, 0o755) })
		if err := os.Chmod(proj, 0o555); err != nil {
			t.Error(err)
		}
	}
	proj := lineProject(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	if err := os.Mkdir(filepath.Join(proj, "journal"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := newLineController(t, up)
	lock(proj)
	out, stderr, code := f.edit(proj)
	if code != 1 || len(f.imports) != 0 {
		t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	wantAll(t, stderr, "nothing sent: an online edit is noted in logix-base.json before it goes")
	_ = os.Chmod(proj, 0o755)

	f.onImport = func(s string) string { lock(proj); return s }
	out, stderr, code = f.edit(proj)
	if code != 0 || len(f.imports) != 1 {
		t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	wantAll(t, stderr, "the edit is live and verified, but logix-base.json was not updated")
}

// What the controller ends up with is what the base records, also where it
// is not quite what was sent: a description lost on the way is said, and the
// next edit does not read it as somebody's change.
func TestLogixOnlineProjectRecordsWhatTheControllerHolds(t *testing.T) {
	desc := "<Description>\n<![CDATA[Who to call]]>\n</Description>\n"
	up := splitUpload(t)
	up = editUpload(t, up, `<Routine Name="Calc" Type="ST">`+"\n", `<Routine Name="Calc" Type="ST">`+"\n"+desc)
	proj := lineProject(t, up)
	f := newLineController(t, up)
	f.onImport = func(s string) string { return strings.Replace(s, desc, "", 1) }
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	out, stderr, code := f.edit(proj)
	if code != 0 || strings.Contains(f.running, desc) {
		t.Fatalf("exit %d:\n%s%s", code, out, stderr)
	}
	wantAll(t, stderr, "not carried by an online edit, the code is the same: routine Line/Calc")
	editProject(t, proj, "Line_Calc.st", "2000", "4000")
	if out, stderr, code := f.edit(proj); code != 0 || len(f.imports) != 2 {
		t.Errorf("the next edit: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
}

// What an earlier write --onto sent counts until an online edit replaces it:
// put back in Studio after that, it is a change made there.
func TestLogixOnlineProjectAfterAWrite(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	f := newLineController(t, saveUpload(t, string(doc))) // loaded
	written := f.running

	// Another routine's verified edit takes the loaded write into the base too.
	beside := lineProject(t, up)
	editProject(t, beside, "Line_Calc.st", "1000", "2000")
	if _, stderr, code := ontoRun(t, beside, up); code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	editProject(t, beside, "Line_Ladder.ld", "GT(", "GE(")
	if out, stderr, code := f.edit(beside); code != 0 || len(f.imports) != 1 {
		t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	if b, err := deploy.ReadBase(beside); err != nil || b.Routines["Line/Calc"].Sent != nil {
		t.Errorf("the loaded write is not in the base: %+v, %v", b, err)
	}
	f.running, f.imports = written, nil

	editProject(t, proj, "Line_Calc.st", "2000", "4000")
	if out, stderr, code := f.edit(proj); code != 0 || len(f.imports) != 1 {
		t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	f.running = written
	out, stderr, code := f.edit(proj, "--routine", "Line/Calc")
	if code != 1 || len(f.imports) != 1 || !strings.Contains(stderr, "changed on the controller since the import") {
		t.Errorf("exit %d, %d import(s): Studio's change must stay:\n%s%s", code, len(f.imports), out, stderr)
	}
}

// A routine written in Studio goes back as Studio had it, parentheses and
// all (logix-diff-st-parens): it used to differ from its own import's
// render, `Shared + 1` against `(Shared + 1)`, and read CHANGED. Untouched,
// nothing differs and nothing is sent; edited beside another routine, only
// that one goes.
func TestLogixOnlineProjectParenthesesAreNoEdit(t *testing.T) {
	up := editUpload(t, splitUpload(t), "Shared := Shared + 1;", "Shared := Shared + 1;   // Studio's spacing")
	proj := lineProject(t, up)
	f := newLineController(t, up)
	out, stderr, code := f.edit(proj)
	if code != 0 || len(f.imports) != 0 || strings.Contains(stderr+out, "differs") {
		t.Errorf("untouched: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	out, stderr, code = f.edit(proj)
	if code != 0 || len(f.imports) != 1 || !strings.Contains(f.running, "Shared := Shared + 1;   // Studio's spacing") || !strings.Contains(f.running, "GE(Shared,3)") {
		t.Errorf("Ladder edited: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	// Edited itself, it goes, with its comment.
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	if out, stderr, code = f.edit(proj); code != 0 || len(f.imports) != 2 || !strings.Contains(f.running, "2000") || !strings.Contains(f.running, "// Studio's spacing") {
		t.Errorf("Calc edited: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
}

// A routine whose text the writer must respell (MOD beside +: Logix ranks
// them differently from nautilus, so the tree's own parentheses go in)
// differs from the controller's, though nobody changed it: said, nothing sent.
func TestLogixOnlineProjectRespelledRoutineDiffersButNothingIsSent(t *testing.T) {
	up := editUpload(t, splitUpload(t), "Shared := Shared + 1;", "Shared := Shared MOD 3 + 1;")
	proj := lineProject(t, up)
	f := newLineController(t, up)
	out, stderr, code := f.edit(proj)
	if code != 0 || len(f.imports) != 0 || !strings.Contains(stderr+out, "differs, though neither the project nor the controller changed it since the import") {
		t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
}

// Studio's exports have CRLF and a byte order mark.
func TestLogixOnlineProjectOntoAStudioExport(t *testing.T) {
	up := splitUpload(t)
	up = editUpload(t, up, `<Routine Name="Calc" Type="ST">`+"\n", `<Routine Name="Calc" Type="ST">`+"\n<Description>\n<![CDATA[Who\nto call]]>\n</Description>\n")
	up = saveUpload(t, "\ufeff"+strings.ReplaceAll(readText(t, up), "\n", "\r\n"))
	proj := lineProject(t, up)
	f := newLineController(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	out, stderr, code := f.edit(proj)
	if code != 0 || len(f.imports) != 1 || strings.Contains(stderr, "not carried by an online edit") {
		t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	if strings.Contains(strings.ReplaceAll(f.imports[0], "\r\n", ""), "\r") || strings.Contains(f.imports[0], "\r\n") {
		t.Errorf("the edit mixes line endings:\n%q", f.imports[0])
	}
}

// preview runs naut logix deploy without a mode, which sends nothing.
func (f *lineController) preview(proj string, more ...string) (stdout, stderr string, code int) {
	f.t.Helper()
	base, n := readText(f.t, filepath.Join(proj, deploy.BaseName)), len(f.imports)
	stdout = captureStdout(f.t, func() int {
		stderr, code = captureStderr(f.t, func() int {
			return runLogixDeploy(append(append([]string{"--agent", f.url}, more...), proj))
		})
		return code
	})
	if len(f.imports) != n || readText(f.t, filepath.Join(proj, deploy.BaseName)) != base {
		f.t.Errorf("a preview changes nothing: %d import(s)", len(f.imports)-n)
	}
	return stdout, stderr, code
}

// Without a mode, a recorded project's deploy says what --online would do.
func TestLogixOnlineProjectPreview(t *testing.T) {
	up := splitUpload(t)
	calc := func(t *testing.T, proj string) { editProject(t, proj, "Line_Calc.st", "1000", "2000") }
	ladder := func(t *testing.T, proj string) { editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(") }
	refuse := func(t *testing.T, proj string) { editProject(t, proj, "nautilus.yaml", "    writes: allowed\n", "") }
	for _, c := range []struct {
		name  string
		setup []func(*testing.T, string)
		f     func(*lineController)
		more  []string
		code  int
		says  []string
		not   []string
	}{
		{name: "nothing changed", says: []string{"nothing to send: the project changes nothing", "nothing sent, and nothing to send", "online edits: allowed"}},
		{name: "one changed", setup: []func(*testing.T, string){calc}, says: []string{"routines to replace:\n  Line/Calc\n", "nothing sent; --online would send routine Line/Calc as an online edit"}},
		{name: "edits refused", setup: []func(*testing.T, string){calc, refuse}, says: []string{"routines to replace:\n  Line/Calc\n", "--online would be refused: refusing an online edit", "target.logix.writes is not allowed", "nothing sent; the routine it would be about is Line/Calc"}, not: []string{"would send routine", "online edits: allowed"}},
		{name: "another comm path", setup: []func(*testing.T, string){calc}, more: []string{"--comm-path", `EmulateEthernet\192.0.2.99`}, says: []string{"routines to replace:\n  Line/Calc\n", `--online would be refused: refusing an online edit at --comm-path EmulateEthernet\192.0.2.99`}, not: []string{"would send routine", "online edits: allowed"}},
		{name: "two changed", setup: []func(*testing.T, string){calc, ladder}, says: []string{"Line/Calc", "Line/Ladder", "--online would send nothing now: the project changed 2 routines"}},
		{name: "two changed, one named", setup: []func(*testing.T, string){calc, ladder}, more: []string{"--routine", "Line/Ladder"}, says: []string{"would send routine Line/Ladder", "routine Line/Calc\n      changed in the project"}},
		{name: "a preset", setup: []func(*testing.T, string){func(t *testing.T, proj string) { editProject(t, proj, "Line_Ladder.ld", "PT := T#5S", "PT := T#7S") }}, says: []string{"would send nothing now", "a download is needed", "naut logix deploy --download sends it"}},
		{name: "counters that do not read", setup: []func(*testing.T, string){calc}, f: func(f *lineController) { f.reads, f.signalErr = 0, errors.New("timeout") }, says: []string{"routines to replace:\n  Line/Calc\n", "would send nothing now", "the change counters could not be read (timeout)"}},
		{name: "no upload", setup: []func(*testing.T, string){calc}, f: func(f *lineController) { f.failUpload = 1 }, code: 1, says: []string{"no route to the controller"}},
		{name: "an upload that does not read", setup: []func(*testing.T, string){calc}, f: func(f *lineController) { f.running = "<RSLogix5000Content><Controller>" }, code: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			for _, s := range c.setup {
				s(t, proj)
			}
			f := newLineController(t, up)
			if c.f != nil {
				c.f(f)
			}
			out, stderr, code := f.preview(proj, c.more...)
			if code != c.code {
				t.Errorf("exit %d, want %d:\n%s%s", code, c.code, out, stderr)
			}
			wantAll(t, out+stderr, c.says...)
			for _, no := range c.not {
				if strings.Contains(out, no) {
					t.Errorf("it promises %q:\n%s", no, out)
				}
			}
			if _, err := os.Stat(filepath.Join(proj, "journal")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a preview has nothing to journal: %v", err)
			}
		})
	}
}

// An edit whose end nobody saw is known again by the note made before it.
func TestLogixOnlineProjectAfterAnEditInDoubt(t *testing.T) {
	up := splitUpload(t)
	raw := readText(t, up)
	const sentBefore = "routine Line/Calc was sent before, by a write or an online edit, and the controller holds the version from before that"
	doubt := func(t *testing.T) (string, *lineController) {
		t.Helper()
		proj := lineProject(t, up)
		editProject(t, proj, "Line_Calc.st", "1000", "2000")
		f := newLineController(t, up)
		f.failUpload = 2
		out, stderr, code := f.edit(proj)
		if code != 1 || len(f.imports) != 1 {
			t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
		}
		wantAll(t, stderr, "verify: OUTCOME UNKNOWN", "`naut logix deploy` on the project, without --online or --download", "Routine Line/Calc not listed: the controller holds the edit", "--online --overwrite Line/Calc sends it again")
		if baseOf(t, proj).Routines["Line/Calc"].Sent == nil {
			t.Error("the base does not say that the routine was sent")
		}
		return proj, f
	}
	again := func(t *testing.T, proj string, f *lineController, want int, more ...string) string {
		t.Helper()
		n := len(f.imports)
		out, stderr, code := f.edit(proj, more...)
		if code != want || len(f.imports) != n+1-want {
			t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports)-n, out, stderr)
		}
		return out + stderr
	}
	t.Run("it took", func(t *testing.T) {
		proj, f := doubt(t)
		if out, stderr, code := f.preview(proj); code != 0 || strings.Contains(out, "Line/Calc") {
			t.Errorf("exit %d, the message says it is not listed:\n%s%s", code, out, stderr)
		}
		out, stderr, code := f.edit(proj)
		if e := baseOf(t, proj).Routines["Line/Calc"]; code != 0 || len(f.imports) != 1 || e.Sent != nil || !strings.Contains(out, "the controller holds what was sent before; commit it") {
			t.Errorf("exit %d, %d import(s), base %+v:\n%s%s", code, len(f.imports), e, out, stderr)
		}
		// Now the base: the old version put back in Studio is a change there.
		edited := f.running
		f.running = raw
		editProject(t, proj, "Line_Calc.st", "2000", "4000")
		wantAll(t, again(t, proj, f, 1, "--overwrite", "Line/Calc"), "it changed on the controller since the import")
		f.running = edited
		again(t, proj, f, 0)
	})
	t.Run("it took, and is edited again at once", func(t *testing.T) {
		proj, f := doubt(t)
		editProject(t, proj, "Line_Calc.st", "2000", "4000")
		again(t, proj, f, 0)
	})
	t.Run("it did not take, or was taken back", func(t *testing.T) {
		proj, f := doubt(t)
		f.running = raw
		wantAll(t, again(t, proj, f, 1), sentBefore)
		out, _, code := f.preview(proj)
		if code != 0 {
			t.Errorf("exit %d", code)
		}
		wantAll(t, out, sentBefore)
		// It holds up no other routine.
		editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
		wantAll(t, again(t, proj, f, 0, "--routine", "Line/Ladder"), "NOT sent", "was sent before, by a write or an online edit")
		again(t, proj, f, 0, "--overwrite", "Line/Calc")
		if e := baseOf(t, proj).Routines["Line/Calc"]; e.Sent != nil {
			t.Errorf("verified, and still %+v", e)
		}
	})
	t.Run("a third version", func(t *testing.T) {
		proj, f := doubt(t)
		f.running = readText(t, controllerEdit(t, up, "3000"))
		wantAll(t, again(t, proj, f, 1), "was changed in the project and on the controller")
		wantAll(t, again(t, proj, f, 1, "--overwrite", "Line/Calc"), "it changed on the controller since the import")
	})
}

// A write --onto that was never loaded, or was taken back in Studio after it
// was: nobody looks at an online edit in between, so it asks for the name.
func TestLogixOnlineProjectAfterAWriteNotHeld(t *testing.T) {
	up := splitUpload(t)
	for name, edit := range map[string][2]string{"code": {"GT(", "GE("}, "a comment": {"RUNG r0", "RUNG r0 (* Lamp on *)"}} {
		t.Run(name, func(t *testing.T) {
			proj := lineProject(t, up)
			editProject(t, proj, "Line_Ladder.ld", edit[0], edit[1])
			if _, stderr, code := ontoRun(t, proj, up); code != 0 {
				t.Fatalf("exit %d:\n%s", code, stderr)
			}
			f := newLineController(t, up)
			out, stderr, code := f.edit(proj)
			if code != 1 || len(f.imports) != 0 || !strings.Contains(stderr, "routine Line/Ladder was sent before, by a write or an online edit") {
				t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			out, stderr, code = f.edit(proj, "--overwrite", "Line/Ladder")
			if code != 0 || len(f.imports) != 1 {
				t.Errorf("named: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			es := journalOf(t, filepath.Join(proj, "journal"))
			if last, _ := json.Marshal(es[len(es)-1]); !strings.Contains(string(last), `"overwrite":["Line/Ladder"]`) {
				t.Errorf("the journal does not say it was named: %s", last)
			}
		})
	}
}

// An import the SDK says it did not make leaves no note once the controller
// is seen to hold the old routine; one whose answer settles nothing does.
func TestLogixOnlineProjectAnImportThatFails(t *testing.T) {
	up := splitUpload(t)
	const refused = `{"ok":false,"error":{"kind":"operation_failed","message":"the import was cancelled due to errors"},"events":[]}`
	for _, c := range []struct {
		name, answer string
		written      bool // a write --onto has sent the routine before
		noted        bool
		says         string
	}{
		{"refused", refused, false, false, "\nThe import did not take: an upload made after it shows routine Line/Calc on the controller as it was before"},
		{"refused, after a write", refused, true, true, "\nThe import did not take: an upload made after it"},
		{"no word", strings.Replace(refused, `"message"`, `"fatal":true,"message"`, 1), false, true, "OUTCOME UNKNOWN"},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			editProject(t, proj, "Line_Calc.st", "1000", "2000")
			more := []string{}
			if c.written {
				if _, stderr, code := ontoRun(t, proj, up); code != 0 {
					t.Fatalf("exit %d:\n%s", code, stderr)
				}
				more = []string{"--overwrite", "Line/Calc"}
			}
			was := baseOf(t, proj)
			f := newLineController(t, up)
			f.failImport = c.answer
			out, stderr, code := f.edit(proj, more...)
			if code != 1 || len(f.imports) != 0 {
				t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			wantAll(t, stderr, c.says)
			if want := map[bool]int{true: 2, false: 1}[c.answer == refused]; f.uploads != want {
				t.Errorf("%d upload(s), want %d", f.uploads, want)
			}
			now := baseOf(t, proj)
			if (now.Routines["Line/Calc"].Sent != nil) != c.noted || c.answer == refused && !reflect.DeepEqual(was, now) {
				t.Errorf("the base: %+v, was %+v", now.Routines["Line/Calc"], was.Routines["Line/Calc"])
			}
			if es := journalOf(t, filepath.Join(proj, "journal")); len(es) != 2 || es[1].Result != "unknown" {
				t.Errorf("journal: %+v", es)
			}
		})
	}
}

// An import answered with an error is the controller's to judge, not the
// SDK's (#1957's re-check, S1).
func TestLogixOnlineProjectARefusedImportIsLookedUp(t *testing.T) {
	up := splitUpload(t)
	raw := readText(t, up)
	start := func(t *testing.T, anyway bool) (string, *lineController) {
		t.Helper()
		proj := lineProject(t, up)
		editProject(t, proj, "Line_Calc.st", "1000", "2000")
		f := newLineController(t, up)
		f.failImport, f.applyAnyway = `{"ok":false,"error":{"kind":"operation_failed","message":"finalize failed"},"events":[]}`, anyway
		return proj, f
	}
	result := func(t *testing.T, proj, want string) {
		t.Helper()
		if es := journalOf(t, filepath.Join(proj, "journal")); len(es) != 2 || string(es[1].Result) != want {
			t.Errorf("journal: %+v", es)
		}
	}
	t.Run("it went in", func(t *testing.T) {
		proj, f := start(t, true)
		out, stderr, code := f.edit(proj)
		if code != 0 || len(f.imports) != 1 || f.uploads != 2 {
			t.Fatalf("exit %d, %d import(s), %d upload(s):\n%s%s", code, len(f.imports), f.uploads, out, stderr)
		}
		wantAll(t, out, "online edit done and verified")
		wantAll(t, stderr, "the controller holds routine Line/Calc as it was sent all the same", "finalize failed")
		result(t, proj, "ok")
		if e := baseOf(t, proj).Routines["Line/Calc"]; e.Sent != nil {
			t.Errorf("not settled: %+v", e)
		}
		// So what comes next is judged right: the project's next edit goes,
		// and one taken back in Studio is a change there.
		f.failImport, f.applyAnyway = "", false
		sent := f.running
		f.running = raw
		if _, stderr, code := f.edit(proj); len(f.imports) != 1 {
			t.Errorf("taken back in Studio, and sent again: exit %d\n%s", code, stderr)
		}
		f.running = sent
		editProject(t, proj, "Line_Calc.st", "2000", "4000")
		if _, stderr, code := f.edit(proj); code != 0 || len(f.imports) != 2 {
			t.Errorf("the next edit: exit %d\n%s", code, stderr)
		}
	})
	t.Run("it went in, and more moved", func(t *testing.T) {
		proj, f := start(t, true)
		f.onImport = func(s string) string { return strings.Replace(s, "GT(", "GE(", 1) }
		_, stderr, code := f.edit(proj)
		if code != 1 || baseOf(t, proj).Routines["Line/Calc"].Sent == nil {
			t.Errorf("exit %d, and the note has to stay:\n%s", code, stderr)
		}
		wantAll(t, stderr, "OUTCOME UNKNOWN")
	})
	for name, set := range map[string]func(*lineController){
		"no upload after it": func(f *lineController) { f.failUpload = 2 },
		"an upload that does not read": func(f *lineController) {
			f.onUpload = func() {
				if f.uploads == 1 {
					f.running = "<RSLogix5000Content>"
				}
			}
		},
		"a third version": func(f *lineController) {
			f.applyAnyway, f.onImport = true, func(s string) string { return strings.Replace(s, "2000", "3000", 1) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			proj, f := start(t, false)
			set(f)
			_, stderr, code := f.edit(proj)
			if code != 1 || baseOf(t, proj).Routines["Line/Calc"].Sent == nil {
				t.Errorf("exit %d, and the note has to stay:\n%s", code, stderr)
			}
			wantAll(t, stderr, "OUTCOME UNKNOWN", "finalize failed", "the next edit of it has to be named: --overwrite Line/Calc")
			result(t, proj, "unknown")
		})
	}
}

// The controller holds what was sent, and only the note of that says so,
// while the project is back at the version from before: somebody may have
// made the same change by hand, so it asks (#1957's re-check, S2).
func TestLogixOnlineProjectPutBackAfterAnEditInDoubt(t *testing.T) {
	up := splitUpload(t)
	for name, c := range map[string]struct{ file, from, to, routine string }{
		"code":      {"Line_Calc.st", "1000", "2000", "Line/Calc"},
		"a comment": {"Line_Ladder.ld", "RUNG r0", "RUNG r0 (* Lamp on *)", "Line/Ladder"},
	} {
		t.Run(name, func(t *testing.T) {
			proj := lineProject(t, up)
			editProject(t, proj, c.file, c.from, c.to)
			f := newLineController(t, up)
			f.failUpload = 2
			if _, stderr, code := f.edit(proj); code != 1 || len(f.imports) != 1 {
				t.Fatalf("exit %d:\n%s", code, stderr)
			}
			editProject(t, proj, c.file, c.to, c.from)
			asks := "routine " + c.routine + " is in the project as it was before the last write or online edit of it, and the controller holds what that one sent"
			refused := func(n int, more ...string) {
				t.Helper()
				out, stderr, code := f.edit(proj, more...)
				if code != 1 || len(f.imports) != n {
					t.Errorf("exit %d, %d import(s), want %d:\n%s%s", code, len(f.imports), n, out, stderr)
				}
				wantAll(t, stderr, asks, "--overwrite "+c.routine)
			}
			refused(1)
			refused(1, "--routine", c.routine)
			// An edit of another routine does not take the note in, which
			// would let this one go the next time.
			editFile(t, filepath.Join(proj, "Line_Logic.fbd"), func(s string) string { return strings.ReplaceAll(s, "Flag", "Lamp") })
			if out, stderr, code := f.edit(proj, "--routine", "Line/Logic"); code != 0 || len(f.imports) != 2 {
				t.Fatalf("another routine: exit %d:\n%s%s", code, out, stderr)
			} else {
				wantAll(t, out, "NOT sent", "is in the project as it was before the last write or online edit of it")
			}
			refused(2)
			// Nor does a write --onto of the project as it now is take the
			// question away: its note is the old version's.
			if _, stderr, code := ontoRun(t, proj, f.save(t)); code != 0 {
				t.Fatalf("write --onto: exit %d:\n%s", code, stderr)
			}
			if out, stderr, code := f.edit(proj); code != 1 || len(f.imports) != 2 {
				t.Errorf("after a write: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			if out, stderr, code := f.edit(proj, "--overwrite", c.routine); code != 0 || len(f.imports) != 3 {
				t.Errorf("named: exit %d:\n%s%s", code, out, stderr)
			}
			if e := baseOf(t, proj).Routines[c.routine]; e.Sent != nil {
				t.Errorf("verified, and still %+v", e)
			}
		})
	}
}

// What moves on the controller during the edit, and is not the edit's: code
// naut cannot read is in doubt, an alarm's state and text are said.
func TestLogixOnlineProjectSeesWhatElseMoved(t *testing.T) {
	alarm := `<Tag Name="Alm" TagType="Base" DataType="ALARM_DIGITAL" Constant="false" ExternalAccess="Read/Write">
<Data Format="Alarm">
<AlarmDigitalParameters Severity="500" EnableIn="true" In="false" InFault="false" Condition="true" AckRequired="true"/>
</Data>
</Tag>
`
	up := withConnector(t, splitUpload(t))
	up = editUpload(t, up, "<DataTypes/>", "<DataTypes/>\n"+`<EncodedData EncodedType="Trend" Name="Odd" EncryptionConfig="8">DDDD</EncodedData>`)
	up = editUpload(t, up, `<Tag Name="GT_01"`, alarm+`<Tag Name="GT_01"`)
	up = editUpload(t, up, "<Text>\n<![CDATA[XIC(Run)GT(", "<Comment>\n<![CDATA[Lamp on once]]>\n</Comment>\n<Text>\n<![CDATA[XIC(Run)GT(")
	for _, c := range []struct {
		name, from, to string
		code           int
		says           []string
	}{
		{"a routine with connectors", `<Wire FromID="6" ToID="4" ToParam="SourceB"/>`, ``, 1, []string{"OUTCOME UNKNOWN", "routine Line/Logic: naut cannot read its code, and the controller's export of it is another than before the edit"}},
		{"an alarm's state", ` In="false"`, ` In="true"`, 0, []string{"alarm state moved during the edit, and is not compared: tag Line.Alm: In false → true"}},
		{"an alarm's severity", `Severity="500"`, `Severity="900"`, 1, []string{"OUTCOME UNKNOWN", "tag Line.Alm"}},
		{"another routine's comment", "Lamp on once", "Lamp on twice", 0, []string{"changed on the controller during the edit, not by it, and only in its text: routine Line/Ladder"}},
		{"nothing", "", "", 0, []string{"with Line/Calc replaced; source-protected, so compared by name, header and parameters only, not by code: encoded Odd"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			editProject(t, proj, "Line_Calc.st", "1000", "2000")
			f := newLineController(t, up)
			f.onImport = func(s string) string {
				if !strings.Contains(s, c.from) {
					t.Errorf("the controller lacks %q", c.from)
				}
				return strings.Replace(s, c.from, c.to, 1)
			}
			out, stderr, code := f.edit(proj)
			if code != c.code || len(f.imports) != 1 {
				t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
			}
			wantAll(t, out+stderr, c.says...)
			if strings.Contains(out+stderr, "not carried by an online edit") || c.from == "" && strings.Contains(out+stderr, "during the edit") {
				t.Errorf("blames the edit, or says more than moved:\n%s%s", out, stderr)
			}
		})
	}
}

// Without a base there is nothing to note an edit in, and one that does not
// verify makes none: a base is written by an import, or a verified edit.
func TestLogixOnlineProjectInDoubtWithoutABase(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	dropBase(t, proj)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	f := newLineController(t, up)
	f.failUpload = 2
	out, stderr, code := f.edit(proj, "--overwrite", "Line/Calc")
	if code != 1 || len(f.imports) != 1 {
		t.Errorf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
	}
	if _, err := os.Stat(filepath.Join(proj, deploy.BaseName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a base file nobody can stand behind: %v", err)
	}
}

// Without a comm path neither the preview nor the edit has a controller to
// read.
func TestLogixOnlineProjectWithoutACommPath(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		return regexp.MustCompile(`(?m)^    comm-path:.*\n`).ReplaceAllString(s, "")
	})
	f := newLineController(t, up)
	for what, run := range map[string]func(string, ...string) (string, string, int){"preview": f.preview, "edit": f.edit} {
		if out, stderr, code := run(proj); code != 2 || f.uploads != 0 || !strings.Contains(stderr, "comm-path") {
			t.Errorf("%s: exit %d, %d upload(s):\n%s%s", what, code, f.uploads, out, stderr)
		}
	}
}
