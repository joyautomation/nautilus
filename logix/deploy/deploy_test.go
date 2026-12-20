package deploy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// fakeAgent is just enough logixd for a deploy: a file store, a
// conversion that "runs" the SDK by handing back canned documents, and a
// controller whose running program is whatever was last imported or
// downloaded to it.
type fakeAgent struct {
	t       *testing.T
	files   map[string][]byte
	running []byte // the controller's project, as the lean L5X an upload+convert yields
	calls   []string
	imports []map[string]any
	// routineImports records whole-routine online imports (ST).
	routineImports []map[string]any
	// routineKeeps makes a routine import leave the controller as it was,
	// so the verify after it finds it different.
	routineKeeps bool
	// readBack, when set, changes what the controller holds right after a
	// routine import or a download takes, as a Logix that gives some of the
	// sent text back differently (an emoji as `&#x01F600;`).
	readBack func([]byte) []byte
	// export, when set, is what an export makes of the project: the SDK
	// encodes source-protected code anew each time.
	export func([]byte) []byte
	// ownDefinitions is put back into the controller after a rung import:
	// such an import brings the routine alone, and the controller keeps the
	// Add-On Instructions only it has.
	ownDefinitions string
	// studioShape makes a routine import renumber an FBD routine's
	// element IDs and reorder its elements, as Studio's import does
	// (measured on Echo, 2026-12-02): a verify must not care.
	studioShape bool
	mode        string
	// startState makes a download refuse unless it switches to Program
	// mode, as the SDK does with a controller in Run.
	startState bool
	// modeFails makes the mode read (not a mode change) answer an error.
	modeFails bool
	// modeSets are the modes asked for, in order; keyswitchRun keeps the
	// controller in its mode whatever is asked (a keyswitch in RUN).
	modeSets     []string
	keyswitchRun bool
	// identity, when set, is what ListIdentity answers.
	identity *logixd.Identity
	// route is what route-identity answers: the controller at the end of
	// a routed path (routeReply), a raw reply (raw), no answer (why) or a
	// refusal (forbid). Unset, the agent predates the route (404).
	route struct {
		id        *logixd.Identity
		raw       []byte
		why       string
		forbid    string
		commPaths []string
	}
	// hook, when set, sees each request before it is answered (#1404:
	// a caller that goes away mid-call).
	hook func(r *http.Request)
	// mu makes the agent answer one request at a time, as the real one's
	// session does: a call its caller abandoned is still being answered
	// while the deploy makes the next, and both reach files, running, mode
	// and plan. Taken after hook (which may block), and let go around
	// plan.opening and plan.is (which the tests write, and may call back).
	mu sync.Mutex
	// callsMu guards calls: a call its caller abandoned is still being
	// answered while the deploy makes the next one.
	callsMu sync.Mutex
	// downloadKeeps makes a download leave the controller as it was, so
	// the verify after it finds it different.
	downloadKeeps bool
	// exportFails fails this many partial exports (a verify that cannot
	// read the controller).
	exportFails int
	// importFails makes the SDK answer a rung import with an error:
	// "refuse" (operation_failed, nothing taken), "refuse-took" (the same
	// answer, but the controller took the rungs all the same) or "fatal"
	// (operation_not_performed: the channel broke after the rungs went).
	importFails string
	// downloadErr, when set, is the agent's answer to a download: its
	// error object (#1759).
	downloadErr map[string]any
	// importErr, when set, is the agent's answer to an online import (rung
	// or routine): its error object, the import not taken (#1759).
	importErr map[string]any
	// gone makes the agent answer not_found (the session was reaped) to
	// this many calls on a session route ending in the key (#1410).
	gone map[string]int
	// importLog makes an import's log carry these events: "skeleton" and
	// "full" are the conversions of a two-step build's skeleton and of a
	// whole project, "import" a program or rung import (aoidata.go).
	importLog map[string][]any
	// fbdOverwrite makes a partial import of an FBD routine partial
	// (*.routine.L5X) into an open project do what Studio's overwrite
	// import did on Echo: the routine and every context tag replaced by
	// the partial's, data included (fbdOverwriteDoc). A download then
	// sends that project. fbdTamper, when set, changes the result, as a
	// Studio that did something the plan did not say.
	fbdOverwrite bool
	fbdTamper    func([]byte) []byte
	// fbdAfter, when set, changes what the controller holds after an FBD
	// download (a write that lands between the download and the verify).
	fbdAfter func([]byte) []byte
	project  string // the project the last session opened
	imported string // the project the last FBD import went into
	// edits and downloads are the controller's change counters (#1757),
	// as Echo moves them: an online import that takes adds
	// onlineEditStep to the first, a download resets it and moves the
	// third. Read through signal (checked); guarded by callsMu.
	edits     uint16
	downloads uint32
	// signalErr, when set, fails the counters' read.
	signalErr error
	// plan is what the agent compares a download with (plancheck_test.go).
	plan planAgent
}

// logFor is the import log the agent answers a call with.
func (f *fakeAgent) logFor(r *http.Request, body map[string]any) []any {
	kind := ""
	switch {
	case r.URL.Path == "/v1/convert":
		in, _ := body["input"].(string)
		out, _ := body["output"].(string)
		switch {
		case !strings.HasSuffix(out, ".ACD") || string(f.files[in]) == "UPLOADED":
		case strings.HasSuffix(in, ".skeleton.L5X"):
			kind = "skeleton"
		default:
			kind = "full"
		}
	case strings.HasSuffix(r.URL.Path, "/partial-import"), strings.HasSuffix(r.URL.Path, "/import-rungs"), strings.HasSuffix(r.URL.Path, "/partial-import-with-target"):
		kind = "import"
	}
	if evs := f.importLog[kind]; kind != "" && evs != nil {
		return evs
	}
	return []any{}
}

func newFakeAgent(t *testing.T, running []byte) (*fakeAgent, *logixd.Client) {
	f := &fakeAgent{t: t, files: map[string][]byte{}, running: running, mode: "Run"}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, logixd.New(srv.URL, "")
}

func (f *fakeAgent) serve(w http.ResponseWriter, r *http.Request) {
	f.callsMu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	f.callsMu.Unlock()
	if f.hook != nil {
		f.hook(r)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/sessions/") {
		f.callsMu.Lock()
		hit := false
		for suffix, n := range f.gone {
			if n > 0 && strings.HasSuffix(r.URL.Path, suffix) {
				f.gone[suffix] = n - 1
				hit = true
			}
		}
		f.callsMu.Unlock()
		if hit {
			w.WriteHeader(404)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"kind": "not_found", "message": "no session S1"}})
			return
		}
	}
	var body map[string]any
	if r.Method != http.MethodGet && !strings.HasPrefix(r.URL.Path, "/v1/files/") {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	if f.planned(w, r, body) {
		return
	}
	ok := func(data any) {
		f.hashed(r, body, data)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data, "events": f.logFor(r, body)})
	}
	switch {
	case r.URL.Path == "/v1/health":
		ok(map[string]any{"service": "logixd", "checksPlan": !f.plan.old})
	case strings.HasSuffix(r.URL.Path, "/download") && f.downloadErr != nil:
		w.WriteHeader(503)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": f.downloadErr})
	case (strings.HasSuffix(r.URL.Path, "/import-rungs") || strings.HasSuffix(r.URL.Path, "/partial-import-with-target")) && f.importErr != nil:
		w.WriteHeader(502)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": f.importErr, "events": f.logFor(r, body)})
	case strings.HasPrefix(r.URL.Path, "/v1/files/"):
		name := strings.TrimPrefix(r.URL.Path, "/v1/files/")
		if r.Method == http.MethodPut {
			raw, _ := readAll(r)
			f.files[name] = raw
			ok(map[string]any{"path": name})
			return
		}
		raw, found := f.files[name]
		if !found {
			w.WriteHeader(404)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"kind": "not_found", "message": name}})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(raw)
	case r.URL.Path == "/v1/convert":
		in, out := body["input"].(string), body["output"].(string)
		switch {
		case strings.HasSuffix(out, ".ACD"):
			// An import: the ACD "is" the L5X it came from.
			f.files[out] = f.files[in]
		default:
			// An export of an uploaded project: the controller's program.
			if string(f.files[in]) == "UPLOADED" {
				f.files[out] = f.running
			} else {
				f.files[out] = f.files[in]
			}
			if f.export != nil {
				f.files[out] = f.export(f.files[out])
			}
		}
		ok(map[string]any{"input": in, "output": out, "bytes": len(f.files[out])})
	case r.URL.Path == "/v1/upload-to-new":
		if f.running == nil {
			w.WriteHeader(500)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{
				"kind": "operation_failed", "message": "RxE_NOT_FOUND - Requested item could not be found.", "fatal": false}})
			return
		}
		f.files[body["output"].(string)] = []byte("UPLOADED")
		ok(map[string]any{})
	case r.URL.Path == "/v1/sessions" && r.Method == http.MethodPost:
		f.project, _ = body["project"].(string)
		ok(map[string]any{"session": "S1", "project": body["project"]})
	case strings.HasSuffix(r.URL.Path, "/build"):
		ok(map[string]any{"target": "DefaultTarget", "elapsedMs": 7})
	case strings.HasSuffix(r.URL.Path, "/save"):
		ok(map[string]any{})
	case strings.HasSuffix(r.URL.Path, "/comm-path"), strings.HasSuffix(r.URL.Path, "/online"), strings.HasSuffix(r.URL.Path, "/offline"):
		ok(map[string]any{"connected": "Online", "commPath": "x"})
	case strings.HasSuffix(r.URL.Path, "/mode") && f.modeFails && r.Method == http.MethodGet:
		w.WriteHeader(500)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"kind": "operation_failed", "message": "mode unavailable", "fatal": false}})
	case strings.HasSuffix(r.URL.Path, "/mode") && r.Method == http.MethodPost:
		f.modeSets = append(f.modeSets, fmt.Sprint(body["mode"]))
		if !f.keyswitchRun {
			f.mode = fmt.Sprint(body["mode"])
		}
		data := map[string]any{"mode": f.mode}
		if f.plan.answer != nil {
			data["check"] = f.plan.answer
		}
		ok(data)
	case strings.HasSuffix(r.URL.Path, "/mode"):
		ok(map[string]any{"mode": f.mode})
	case r.URL.Path == "/v1/route-identity":
		f.callsMu.Lock()
		f.route.commPaths = append(f.route.commPaths, fmt.Sprint(body["commPath"]))
		f.callsMu.Unlock()
		switch {
		case f.route.forbid != "":
			w.WriteHeader(403)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"kind": "forbidden", "message": f.route.forbid}})
		case f.route.why != "":
			ok(map[string]any{"commPath": body["commPath"], "answered": false, "why": f.route.why})
		case f.route.raw != nil:
			ok(map[string]any{"commPath": body["commPath"], "answered": true, "reply": base64.StdEncoding.EncodeToString(f.route.raw)})
		case f.route.id != nil:
			ok(map[string]any{"commPath": body["commPath"], "answered": true, "reply": base64.StdEncoding.EncodeToString(routeReply(*f.route.id))})
		default:
			w.WriteHeader(404)
		}
	case r.URL.Path == "/v1/list-identity":
		if f.identity == nil {
			ok(map[string]any{"address": body["address"], "answered": false, "why": "no answer"})
			return
		}
		ok(map[string]any{"address": body["address"], "answered": true, "reply": f.identityReply()})
	case strings.HasSuffix(r.URL.Path, "/partial-import-with-target"):
		f.routineImports = append(f.routineImports, body)
		if f.routineKeeps {
			ok(map[string]any{})
			return
		}
		file := body["file"].(string)
		f.running = f.files[file]
		if full, ok := f.files[strings.TrimSuffix(file, ".routine.L5X")+".L5X"]; ok {
			f.running = full
		}
		if f.studioShape {
			f.running = studioReshaped(f.running)
		}
		if f.readBack != nil {
			f.running = f.readBack(f.running)
		}
		f.tookEdit()
		ok(map[string]any{})
	case strings.HasSuffix(r.URL.Path, "/partial-import") && f.fbdOverwrite && strings.HasSuffix(body["file"].(string), ".routine.L5X"):
		cur := f.files[f.project]
		if string(cur) == "UPLOADED" {
			cur = f.running
		}
		merged := fbdOverwriteDoc(f.t, cur, f.files[body["file"].(string)])
		if f.fbdTamper != nil {
			merged = f.fbdTamper(merged)
		}
		f.files[f.project], f.imported = merged, f.project
		ok(map[string]any{})
	case strings.HasSuffix(r.URL.Path, "/partial-import"):
		// A program imported over the skeleton: the project is now the
		// full generated document, which is what the deploy also staged.
		file := body["file"].(string)
		if full, ok := f.files[strings.TrimSuffix(file, ".program.L5X")+".L5X"]; ok {
			dir := file[:strings.LastIndex(file, "/")+1]
			f.files[dir+"merged.ACD"] = full
			for name := range f.files {
				if strings.HasSuffix(name, ".ACD") && strings.HasPrefix(name, dir) && !strings.Contains(name, "before") && !strings.Contains(name, "after") {
					f.files[name] = full
				}
			}
		}
		ok(map[string]any{})
	case strings.HasSuffix(r.URL.Path, "/partial-export") && f.exportFails > 0:
		f.exportFails--
		w.WriteHeader(500)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"kind": "operation_failed", "message": "export failed", "fatal": false}})
	case strings.HasSuffix(r.URL.Path, "/partial-export"):
		f.files[body["output"].(string)] = f.running
		ok(map[string]any{})
	case strings.HasSuffix(r.URL.Path, "/import-rungs") && f.importFails != "":
		kind, fatal := "operation_failed", false
		if f.importFails == "fatal" {
			kind, fatal = "operation_not_performed", true
		}
		if f.importFails != "refuse" {
			f.running = f.files[body["file"].(string)]
			f.tookEdit()
		}
		w.WriteHeader(500)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"kind": kind, "message": "rung 1 does not verify", "fatal": fatal}})
	case strings.HasSuffix(r.URL.Path, "/import-rungs"):
		f.imports = append(f.imports, body)
		// The controller now runs the imported rungs. The cold path staged
		// the whole generated project beside the rung partial, and a later
		// upload shows that; the warm path staged only the partial, which
		// carries the routine a later export shows.
		file := body["file"].(string)
		f.running = f.files[file]
		if full, ok := f.files[strings.TrimSuffix(file, ".rungs.L5X")+".L5X"]; ok {
			f.running = full
			if own := f.ownDefinitions; own != "" {
				f.running = []byte(strings.Replace(string(full), "<AddOnInstructionDefinitions/>", "<AddOnInstructionDefinitions>"+own+"</AddOnInstructionDefinitions>", 1))
			}
		}
		f.tookEdit()
		ok(map[string]any{"insertPosition": body["insertPosition"], "replaceCount": body["replaceCount"], "onlineOption": body["onlineOption"], "elapsedMs": 3})
	case strings.HasSuffix(r.URL.Path, "/download"):
		if f.startState && (f.mode == "Run" || body["ensureProgramMode"] == true) {
			// The SDK's answer, its status lines with it (on Echo, ~20).
			w.WriteHeader(500)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false,
				"error": map[string]any{"kind": "operation_failed", "type": "OperationFailedException",
					"message": "RxE_INVALID_START_STATE - Invalid start state.  Internal error. (C:\\work\\DemoLine.ACD)", "fatal": false},
				"events": []any{
					map[string]any{"kind": "status", "source": "Download", "message": "Preparing the download"},
					map[string]any{"kind": "error", "source": "Download", "message": "Failed to download to the controller"},
				}})
			return
		}
		switch {
		case f.downloadKeeps:
		case f.fbdOverwrite && f.imported != "":
			f.running = f.files[f.imported]
			if f.fbdAfter != nil {
				f.running = f.fbdAfter(f.running)
			}
		default:
			f.running = f.generated()
			if f.readBack != nil {
				f.running = f.readBack(f.running)
			}
		}
		f.callsMu.Lock()
		f.edits, f.downloads = 0, f.downloads+1
		f.callsMu.Unlock()
		f.mode = "Program"
		data := map[string]any{}
		if f.plan.answer != nil {
			data["check"] = f.plan.answer
		}
		ok(data)
	case r.Method == http.MethodDelete:
		ok(map[string]any{})
	default:
		f.t.Errorf("fake agent: unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}
}

// generated finds the full project L5X the deploy staged.
// generated is the whole staged document — never a partial (rungs,
// routine, program) nor the skeleton of a two-step build, and never an
// upload. Map order is random, so every other candidate must be excluded
// by name or this picks the wrong file one run in three.
func (f *fakeAgent) generated() []byte {
	for name, raw := range f.files {
		if !strings.HasSuffix(name, ".L5X") {
			continue
		}
		base := name[strings.LastIndex(name, "/")+1:]
		if strings.Count(base, ".") != 1 || strings.Contains(name, "before") || strings.Contains(name, "after") {
			continue
		}
		return raw
	}
	return nil
}

func readAll(r *http.Request) ([]byte, error) {
	buf := make([]byte, 0, 1<<16)
	tmp := make([]byte, 4096)
	for {
		n, err := r.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			return buf, nil
		}
	}
}

func demoSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "writer", "testdata", "demoline.ld"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func target() Target {
	return Target{Controller: "DemoLine", Revision: "38.11", CommPath: `AB_ETH-1\1.2.3.4\Backplane\0`}
}

func TestBuildOnlyReportsWhatTheControllerNeeds(t *testing.T) {
	src := demoSource(t)
	// The controller runs the same logic.
	same, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	_, c := newFakeAgent(t, same)
	rep, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: BuildOnly})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Same || rep.Applied != BuildOnly || rep.Rungs != 2 || rep.Build == 0 {
		t.Errorf("report = %+v", rep)
	}

	// A rung change.
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	rep, err = Run(context.Background(), edited, Options{Client: c, Target: target(), Mode: BuildOnly})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Same || rep.TagsChanged || len(rep.Diffs) != 1 || !strings.Contains(rep.Diffs[0], "XIO(HiLevelAlm)") {
		t.Errorf("report = %+v", rep)
	}
}

func TestOnlineEditReplacesTheRungsAndVerifies(t *testing.T) {
	src := demoSource(t)
	same, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	f, c := newFakeAgent(t, same)
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	rep, err := Run(context.Background(), edited, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Applied != Online || !rep.Verified || rep.Replaced != 2 || rep.ModeAfter != "Run" {
		t.Errorf("report = %+v", rep)
	}
	if len(f.imports) != 1 || f.imports[0]["onlineOption"] != "FinalizeEdits" || f.imports[0]["replaceCount"] != float64(2) || f.imports[0]["insertPosition"] != float64(0) {
		t.Errorf("import-rungs = %v", f.imports)
	}
	if !strings.HasSuffix(f.imports[0]["file"].(string), "DemoLine.rungs.L5X") {
		t.Errorf("imported %v, want the rungs partial", f.imports[0]["file"])
	}
	for _, call := range f.calls {
		if strings.HasSuffix(call, "/download") {
			t.Error("an online edit must never download")
		}
	}
}

func TestOnlineEditRefusesATagChange(t *testing.T) {
	src := demoSource(t)
	same, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	f, c := newFakeAgent(t, same)
	edited := strings.Replace(src, "    HiLevelAlm : BOOL;", "    HiLevelAlm : BOOL;\n    Extra : DINT;", 1)
	rep, err := Run(context.Background(), edited, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed})
	var nd *NeedsDownloadError
	if !errors.As(err, &nd) || !rep.TagsChanged {
		t.Fatalf("err = %v, report = %+v", err, rep)
	}
	if len(f.imports) != 0 {
		t.Error("the refused edit still imported rungs")
	}
}

func TestDownloadVerifies(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, []byte(`<?xml version="1.0"?><RSLogix5000Content><Controller Name="DemoLine"><Programs/></Controller></RSLogix5000Content>`))
	rep, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Applied != Download || !rep.Verified || !rep.RoutineMissing || rep.ModeAfter != "Program" {
		t.Errorf("report = %+v", rep)
	}
	if len(f.imports) != 0 {
		t.Error("a download must not also import rungs")
	}
}

func TestSubsetDiagnosticsStopEverything(t *testing.T) {
	f, c := newFakeAgent(t, nil)
	src := "PROGRAM P\nVAR X : BOOL; Y : BOOL; tp : TP; END_VAR\nLD\n  RUNG r X tp:TP(PT := T#1S) ( Y )\nEND_LD\nEND_PROGRAM\n"
	_, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed})
	var de *DiagError
	if !errors.As(err, &de) {
		t.Fatalf("err = %v", err)
	}
	// The block's own rule among them (a one-line VAR's declaration now
	// also gets its type rule, ahead of it).
	found := false
	for _, d := range de.Diags {
		found = found || d.Rule == "logix/fb"
	}
	if !found {
		t.Fatalf("err = %v, want a logix/fb diagnostic", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("the agent was called despite the diagnostic: %v", f.calls)
	}
}

// A controller that has never been downloaded to cannot be uploaded from;
// the deploy treats that as "needs a download", and after the download the
// verification upload works.
func TestEmptyControllerNeedsADownload(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, nil)
	rep, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: BuildOnly})
	if err != nil || !rep.RoutineMissing || rep.Same {
		t.Fatalf("err = %v, report = %+v", err, rep)
	}
	_, err = Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Online, Writes: WritesAllowed})
	var nd *NeedsDownloadError
	if !errors.As(err, &nd) || !nd.RoutineMissing {
		t.Fatalf("online on an empty controller: err = %v", err)
	}
	rep, err = Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed})
	if err != nil || rep.Applied != Download || !rep.Verified {
		t.Fatalf("download: err = %v, report = %+v", err, rep)
	}
	if len(f.imports) != 0 {
		t.Error("a download must not import rungs")
	}
}

// A plain download to a controller in Run is refused by the SDK with
// RxE_INVALID_START_STATE; the error says what to do instead and keeps
// the SDK's own text underneath (#379). Asked for Program mode and still
// refused (a keyswitch in RUN), the hint would be wrong: the SDK's answer
// goes as it is, in doubt, since the agent may have switched the mode in
// the same call (#1404).
func TestDownloadInRunSaysToSwitchToProgramMode(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, nil)
	f.startState = true
	_, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed})
	var se *StartStateError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v (%T)", err, err)
	}
	if se.Mode != "Run" || !strings.Contains(err.Error(), "the controller is in Run mode") ||
		!strings.Contains(err.Error(), `"Show a New Plan…"`) || !strings.Contains(err.Error(), "--program-mode") {
		t.Errorf("message = %q", err)
	}
	if strings.Contains(err.Error(), "RxE_") {
		t.Errorf("the message carries the SDK's code: %q", err)
	}
	if raw := se.Raw.Error(); !strings.Contains(raw, "RxE_INVALID_START_STATE") || !strings.Contains(raw, "Failed to download to the controller") {
		t.Errorf("raw = %q", raw)
	}
	if (&StartStateError{}).Error() == "" || !strings.Contains((&StartStateError{}).Error(), "is not in Program mode") {
		t.Errorf("no mode: %q", (&StartStateError{}).Error())
	}

	// Program mode asked for, and refused all the same.
	_, err = Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine"})
	var ou *OutcomeUnknownError
	if errors.As(err, &se) || !errors.As(err, &ou) || !strings.Contains(err.Error(), "RxE_INVALID_START_STATE") {
		t.Errorf("program mode, refused: %v (%T)", err, err)
	}
}

// The warm path: one session, several edits, one upload.
func TestSessionEditsWithoutReopening(t *testing.T) {
	src := demoSource(t)
	same, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	f, c := newFakeAgent(t, same)
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	uploads := func() int {
		n := 0
		for _, call := range f.calls {
			if strings.HasSuffix(call, "/upload-to-new") {
				n++
			}
		}
		return n
	}
	if uploads() != 1 {
		t.Fatalf("%d uploads at connect", uploads())
	}
	rep, err := s.Edit(context.Background(), src)
	if err != nil || !rep.Same {
		t.Fatalf("same program: err=%v report=%+v", err, rep)
	}
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	rep, err = s.Edit(context.Background(), edited)
	if err != nil || rep.Applied != Online || !rep.Verified || rep.Replaced != 2 {
		t.Fatalf("edit: err=%v report=%+v", err, rep)
	}
	// A second edit replaces what the first left, still on the same session.
	again := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm /LevelPct ( RunCmd )", 1)
	again = strings.Replace(again, "    LevelPct   : REAL;", "    LevelPct   : REAL;", 1)
	rep, err = s.Edit(context.Background(), strings.Replace(edited, "RUNG alarm", "RUNG alarm2", 1))
	if err != nil || !rep.Same {
		// a rung rename changes no logic
		t.Fatalf("rename: err=%v report=%+v", err, rep)
	}
	rep, err = s.Edit(context.Background(), src)
	if err != nil || rep.Applied != Online || !rep.Verified {
		t.Fatalf("revert: err=%v report=%+v", err, rep)
	}
	if uploads() != 1 || len(f.imports) != 2 {
		t.Errorf("uploads=%d imports=%d, want 1 and 2", uploads(), len(f.imports))
	}
	_ = again
}

func TestSessionRefusesATagChange(t *testing.T) {
	src := demoSource(t)
	same, _, _ := writer.Write(src, writer.Options{Controller: "DemoLine"})
	f, c := newFakeAgent(t, same)
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: target()}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	edited := strings.Replace(src, "    HiLevelAlm : BOOL;", "    HiLevelAlm : BOOL;\n    Extra : DINT;", 1)
	_, err = s.Edit(context.Background(), edited)
	var nd *NeedsDownloadError
	if !errors.As(err, &nd) {
		t.Fatalf("err = %v", err)
	}
}

func TestSessionOnAnEmptyControllerNeedsADownload(t *testing.T) {
	_, c := newFakeAgent(t, nil)
	_, err := connect(context.Background(), Options{Client: c, Target: target()})
	var nd *NeedsDownloadError
	if !errors.As(err, &nd) || !nd.RoutineMissing {
		t.Fatalf("err = %v", err)
	}
}

// An ST program edits online as a whole-routine import and verifies by
// the routine's text.
func TestSessionEditsAnSTRoutine(t *testing.T) {
	src := "PROGRAM Calc\nVAR_EXTERNAL\n  A : REAL;\n  B : REAL;\nEND_VAR\nB := A * 2.0;\nEND_PROGRAM\n"
	same, _, _ := writer.WriteST(src, writer.Options{Controller: "DemoLine"})
	f, c := newFakeAgent(t, same)
	tgt := target()
	tgt.Language = "st"
	s, err := connect(context.Background(), f.checked(Options{Client: c, Target: tgt}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	rep, err := s.Edit(context.Background(), src)
	if err != nil || !rep.Same {
		t.Fatalf("same: err=%v report=%+v", err, rep)
	}
	edited := strings.Replace(src, "B := A * 2.0;", "B := A * 3.0;", 1)
	rep, err = s.Edit(context.Background(), edited)
	if err != nil || rep.Applied != Online || !rep.Verified {
		t.Fatalf("edit: err=%v report=%+v", err, rep)
	}
	if len(f.imports) != 0 || len(f.routineImports) != 1 || f.routineImports[0]["onlineOption"] != "FinalizeEdits" {
		t.Errorf("imports: rungs=%d routines=%v", len(f.imports), f.routineImports)
	}
}

// A program with user blocks is built in two steps: skeleton, then the
// program as a partial import.
func TestDeployBuildsAnAOIProjectInTwoSteps(t *testing.T) {
	motor, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "lib", "motor.ld"))
	src, _ := os.ReadFile(filepath.Join("..", "writer", "testdata", "conformance", "aoi", "Main.ld"))
	tgt := target()
	tgt.Libs = []string{string(motor)}
	f, c := newFakeAgent(t, nil)
	rep, err := Run(context.Background(), string(src), Options{Client: c, Target: tgt, Mode: Download, ByFlags: Typed})
	if err != nil || rep.Applied != Download || !rep.Verified {
		t.Fatalf("err=%v report=%+v", err, rep)
	}
	var partialImports, converts int
	for _, call := range f.calls {
		if strings.HasSuffix(call, "/partial-import") {
			partialImports++
		}
		if strings.HasSuffix(call, "/convert") {
			converts++
		}
	}
	if partialImports != 1 {
		t.Errorf("partial imports = %d, want 1 (the program over the skeleton)", partialImports)
	}
	if _, ok := f.files["deploy-"+""]; ok {
		t.Error("unexpected")
	}
	for name := range f.files {
		if strings.HasSuffix(name, ".skeleton.L5X") {
			if !strings.Contains(string(f.files[name]), "NOP()") || strings.Contains(string(f.files[name]), "MotorStarter(m101") {
				t.Error("the skeleton should carry a NOP routine and no call")
			}
		}
	}
}

// A project with side code has two programs with a MainRoutine: the
// program's and the side program "Nautilus". The session must edit the
// program's, whatever order the controller's routines come back in — a
// map — so this connects several times; before the fix about half the
// sessions picked Nautilus/MainRoutine and refused the edit as "does not
// run this program's routine yet" (found on Echo, #375).
func TestSessionEditsTheProgramNotTheSideProgram(t *testing.T) {
	src := demoSource(t)
	tgt := target()
	tgt.Side = writer.Side{Heartbeat: "Nautilus_Scan"}
	same, _, err := writer.Write(src, writer.Options{Controller: "DemoLine", Side: tgt.Side})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(same), `<Program Name="`+writer.SideProgram+`"`) {
		t.Fatal("fixture has no side program")
	}
	edited := strings.Replace(src, "/StopPB ( RunCmd )", "/StopPB /HiLevelAlm ( RunCmd )", 1)
	for i := 0; i < 12; i++ {
		f, c := newFakeAgent(t, same)
		s, err := connect(context.Background(), f.checked(Options{Client: c, Target: tgt}))
		if err != nil {
			t.Fatal(err)
		}
		rep, err := s.Edit(context.Background(), edited)
		if err != nil || rep.Applied != Online || !rep.Verified || rep.Program != "MainProgram" {
			t.Fatalf("connect %d: err=%v report=%+v", i, err, rep)
		}
		// And the next edit compares with what the first left.
		rep, err = s.Edit(context.Background(), edited)
		if err != nil || !rep.Same {
			t.Fatalf("connect %d, again: err=%v report=%+v", i, err, rep)
		}
		_ = s.Close(context.Background())
	}
}

func keepTarget(t *testing.T) Target {
	o := keepOptions(t)
	tgt := target()
	tgt.PeriodMs, tgt.Libs, tgt.Inits, tgt.Tags, tgt.Descs, tgt.Side = o.PeriodMs, o.Libs, o.Inits, o.Tags, o.Descs, o.Side
	return tgt
}

// A download keeps the controller's values (#273): the upload comes before
// the import, and what is downloaded carries the controller's data.
func TestDownloadKeepsTheControllersValues(t *testing.T) {
	f, c := newFakeAgent(t, running(t))
	// A new rung, so there is something to download.
	src := strings.Replace(keepSource(t), "END_LD", "  RUNG extra\n    StopPB ( HiLevelAlm )\nEND_LD", 1)
	var lines []string
	rep, err := Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine",
		Log: func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }})
	if err != nil || !rep.Verified {
		t.Fatalf("err = %v, report = %+v", err, rep)
	}
	if rep.Values == nil || len(rep.Values.Kept) != 12 {
		t.Fatalf("values = %+v", rep.Values)
	}
	upload, convert := -1, -1
	for i, call := range f.calls {
		if upload < 0 && strings.HasSuffix(call, "/upload-to-new") {
			upload = i
		}
		if convert < 0 && strings.HasSuffix(call, "/convert") {
			convert = i
		}
	}
	if upload < 0 || upload > convert {
		t.Errorf("the upload must come before the project's import: %v", f.calls)
	}
	uploads := 0
	for _, call := range f.calls {
		if strings.HasSuffix(call, "/upload-to-new") {
			uploads++
		}
	}
	if uploads != 2 {
		t.Errorf("%d uploads, want 2 (before, which also decides the values, and after)", uploads)
	}
	dl, _ := l5x.Parse(f.running)
	if v := tagIn(t, dl, "", "HiLevelSP").Value; v != 72.5 {
		t.Errorf("downloaded HiLevelSP = %v, want the controller's 72.5", v)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "tag values: 12 kept from the controller") {
		t.Errorf("log = %v", lines)
	}

	// --reset-values: the project's values, and no upload before the build.
	f, c = newFakeAgent(t, running(t))
	rep, err = Run(context.Background(), src, Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, ResetValues: true, ProgramMode: true, Confirm: "DemoLine"})
	if err != nil || rep.Values != nil {
		t.Fatalf("err = %v, values = %+v", err, rep.Values)
	}
	dl, _ = l5x.Parse(f.running)
	if v := tagIn(t, dl, "", "HiLevelSP").Value; v != 85.0 {
		t.Errorf("reset: HiLevelSP = %v, want the project's 85", v)
	}
}

// A build reports what a download would do with the values; an online
// edit does not look at them.
func TestBuildReportsTheValuePlan(t *testing.T) {
	_, c := newFakeAgent(t, running(t))
	o := keepTarget(t)
	o.Tags["SpareSP"], o.Inits["SpareSP"] = "REAL", 5.0
	src := strings.Replace(keepSource(t), "SpareSP    : DINT;", "SpareSP    : REAL;", 1)
	src = strings.Replace(src, "GE(SpareSP, 0)", "GE(SpareSP, 0.0)", 1)
	rep, err := Run(context.Background(), src, Options{Client: c, Target: o, Mode: BuildOnly})
	if err != nil || rep.Values == nil || len(rep.Values.Reset) != 1 || rep.Values.Reset[0] != "SpareSP: DINT → REAL" {
		t.Fatalf("err = %v, values = %+v", err, rep.Values)
	}
}

// A plain download to a controller in Run is refused as soon as the mode
// is read, before the import and build; the same answer as the SDK's
// late refusal (#391).
func TestDownloadInRunRefusedBeforeBuild(t *testing.T) {
	src := demoSource(t)
	for _, mode := range []string{"Run", "Remote Run"} {
		f, c := newFakeAgent(t, running(t))
		f.mode = mode
		f.startState = true
		rep, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed})
		var se *StartStateError
		if !errors.As(err, &se) || se.Mode != mode {
			t.Fatalf("%s: err = %v (%T)", mode, err, err)
		}
		if rep == nil || rep.ModeBefore != mode {
			t.Errorf("%s: report = %+v", mode, rep)
		}
		for _, call := range f.calls {
			if strings.HasSuffix(call, "/build") || strings.HasSuffix(call, "/download") || strings.HasSuffix(call, "/save") {
				t.Errorf("%s: %s ran after the refusal; calls = %v", mode, call, f.calls)
			}
		}
		// Reset-values downloads are refused early too.
		if _, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed, ResetValues: true}); !errors.As(err, &se) {
			t.Errorf("%s reset: err = %v", mode, err)
		}
	}
}

// Program mode asked for: the download goes ahead, the mode switched as a
// step of its own first. A mode that is not Run goes ahead too.
func TestDownloadProgramModeSkipsTheModeCheck(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, running(t))
	f.startState = false
	rep, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine", ResetValues: true})
	if err != nil || rep.Applied != Download {
		t.Fatalf("err = %v, report = %+v", err, rep)
	}
	if strings.Join(f.modeSets, ",") != "Program" {
		t.Errorf("modes asked for = %v, want Program before the download", f.modeSets)
	}
	// Program mode on the controller: a plain download proceeds.
	f2, c2 := newFakeAgent(t, running(t))
	f2.mode = "Program"
	if rep, err := Run(context.Background(), src, Options{Client: c2, Target: target(), Mode: Download, ByFlags: Typed}); err != nil || rep.Applied != Download {
		t.Fatalf("program mode: err = %v", err)
	}
}

// A mode read that fails falls through to today's behaviour: the download
// is tried, and the SDK's own late refusal still gets the same answer.
func TestDownloadModeReadFailureFallsThrough(t *testing.T) {
	src := demoSource(t)
	f, c := newFakeAgent(t, running(t))
	f.modeFails, f.startState = true, true
	_, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed})
	var se *StartStateError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v (%T)", err, err)
	}
	built := false
	for _, call := range f.calls {
		built = built || strings.HasSuffix(call, "/build")
	}
	if !built {
		t.Errorf("the download did not get as far as the build: %v", f.calls)
	}
	f.startState = false
	if rep, err := Run(context.Background(), src, Options{Client: c, Target: target(), Mode: Download, ByFlags: Typed}); err != nil || rep.Applied != Download {
		t.Fatalf("download with a failing mode read: err = %v", err)
	}
}

// A Logix warning the project switches off (Target.Quiet, from check:
// disable:) is not in a deploy's report; on, it is, with its rule.
func TestDeployLeavesOutAQuietWarning(t *testing.T) {
	src := "PROGRAM Main\nVAR\n    a : BOOL;\nEND_VAR\na := PEER_READY();\nEND_PROGRAM\n"
	tg := target()
	tg.Language = "st"
	same, _, _ := writer.WriteST(src, writer.Options{Controller: "DemoLine"})
	_, c := newFakeAgent(t, same)
	rep, err := Run(context.Background(), src, Options{Client: c, Target: tg, Mode: BuildOnly})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 1 || !strings.HasSuffix(rep.Warnings[0], "[logix/pair-state]") {
		t.Errorf("warnings %q, want the pair-state warning with its rule", rep.Warnings)
	}
	tg.Quiet = map[string]bool{writer.PairStateRule: true}
	rep, err = Run(context.Background(), src, Options{Client: c, Target: tg, Mode: BuildOnly})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 0 {
		t.Errorf("switched off: warnings %q", rep.Warnings)
	}
}

var (
	fbdElementLineRe = regexp.MustCompile(`^\s*<(IRef|ORef|ICon|OCon|Block|AddOnInstruction|JSR|TextBox)\b`)
	fbdIDRe          = regexp.MustCompile(`\b(ID|FromID|ToID)="(\d+)"`)
)

// studioReshaped is doc as Studio's import leaves an FBD routine: each
// element and wire ID renumbered, and each sheet's elements in the other
// order. One element per line, as the writer writes them.
func studioReshaped(doc []byte) []byte {
	lines := strings.Split(string(doc), "\n")
	var out, els []string
	flush := func() {
		for i := len(els) - 1; i >= 0; i-- {
			out = append(out, els[i])
		}
		els = nil
	}
	for _, l := range lines {
		l = fbdIDRe.ReplaceAllStringFunc(l, func(m string) string {
			sub := fbdIDRe.FindStringSubmatch(m)
			n, _ := strconv.Atoi(sub[2])
			return fmt.Sprintf(`%s="%d"`, sub[1], n+100)
		})
		if fbdElementLineRe.MatchString(l) {
			els = append(els, l)
			continue
		}
		flush()
		out = append(out, l)
	}
	flush()
	return []byte(strings.Join(out, "\n"))
}
