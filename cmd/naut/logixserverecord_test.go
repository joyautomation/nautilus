package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// The editor's online edit of a recorded project, through the plane `naut
// logix serve --project` builds for it: the plan first, then that plan or
// nothing. What the edit itself does is logixprojectedit_test.go's.

// linePlane is that plane for proj, and its Plan with the progress kept.
func linePlane(t *testing.T, f *lineController, proj string) (plan func(routine string) (*facade.EditPlan, error), said *[]string) {
	t.Helper()
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Setenv("NAUTILUS_TOKEN", "")
	p, err := loadLogixRecord(proj)
	if err != nil {
		t.Fatal(err)
	}
	plane, release := recordedProgramPlane(proj, p, logixd.New(f.url, ""))
	t.Cleanup(release)
	if plane.Deploy != nil || plane.Download != nil || plane.Plan != nil || plane.Warm != nil || plane.RunAfter != nil {
		t.Error("a recorded project's plane has the one-routine ways to send too")
	}
	said = &[]string{}
	return func(routine string) (*facade.EditPlan, error) {
		return plane.Recorded.Plan(facade.WithRequester(context.Background(), asked), routine, func(s string) { *said = append(*said, s) })
	}, said
}

func sendPlan(ep *facade.EditPlan, said *[]string) (*deploy.Report, error) {
	return ep.Send(facade.WithRequester(context.Background(), asked), func(s string) { *said = append(*said, s) })
}

// The plan shows the routine and what else differs, and changes nothing. The
// send sends that routine alone, verifies it, settles it and journals it,
// with nothing said on stdout, which is nobody's here.
func TestLogixServeRecordedPlanThenSend(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	f := newLineController(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	out := captureStdout(t, func() int {
		plan, said := linePlane(t, f, proj)
		was := readText(t, filepath.Join(proj, deploy.BaseName))
		ep, err := plan("Line/Calc")
		if err != nil {
			t.Fatal(err)
		}
		if ep.Token == "" || ep.Refused != "" || ep.Same || len(f.imports) != 0 || readText(t, filepath.Join(proj, deploy.BaseName)) != was {
			t.Fatalf("plan = %+v, %d import(s)", ep, len(f.imports))
		}
		wantAll(t, strings.Join(ep.Lines, "\n"), "routines to replace:\n  Line/Calc\n", "NOT sent, the controller's stays:\n  routine Line/Ladder\n")
		if again, err := plan("Line/Calc"); err != nil || again.Token != ep.Token {
			t.Errorf("the same plan has another token: %+v, %v", again, err)
		}
		rep, err := sendPlan(ep, said)
		if err != nil || !rep.Verified || rep.Applied != deploy.Online || len(f.imports) != 1 {
			t.Fatalf("send: %+v, %v, %d import(s)", rep, err, len(f.imports))
		}
		wantAll(t, strings.Join(*said, "\n"), "uploading the project", "verified: the controller at", "Line/Calc is settled; commit it")
		return 0
	})
	if out != "" {
		t.Errorf("said on stdout: %s", out)
	}
	raw, _ := os.ReadFile(up)
	rest, el := routineEl(t, []byte(f.running), "Calc")
	if was, _ := routineEl(t, raw, "Calc"); rest != was || !strings.Contains(el, "2000") {
		t.Errorf("want Calc changed, and nothing else:\n%s", f.running)
	}
	es := journalOf(t, filepath.Join(proj, "journal"))
	if len(es) != 2 || es[0].Source != audit.SourceIDE || es[0].Detail["caller"] != asked.Caller || es[0].Detail["routine"] != "Calc" || es[1].Result != audit.ResultOK {
		t.Errorf("journal: %+v", es)
	}
}

// Anything that moved between the plan and the send is a plan nobody saw:
// nothing is sent.
func TestLogixServeRecordedSendsOnlyThePlanSeen(t *testing.T) {
	up := splitUpload(t)
	manifest := func(from, to string) func(*testing.T, *lineController, string) {
		return func(t *testing.T, _ *lineController, proj string) { editProject(t, proj, "nautilus.yaml", from, to) }
	}
	planAgain := func(err error) bool { return errors.As(err, new(*deploy.PlanAgainError)) }
	changed := func(err error) bool { return errors.As(err, new(*deploy.ControllerChangedError)) }
	for _, c := range []struct {
		name string
		then func(*testing.T, *lineController, string)
		is   func(error) bool
		says string
	}{
		{"an edit in Studio", func(t *testing.T, f *lineController, _ string) {
			f.running, f.counter = readText(t, controllerEdit(t, up, "3000")), f.counter+2
		}, changed, "its change counters moved"},
		{"counters that do not read", func(_ *testing.T, f *lineController, _ string) { f.reads, f.signalErr = 0, errors.New("timeout") }, changed, "timeout"},
		{"the file", func(t *testing.T, _ *lineController, proj string) {
			editProject(t, proj, "Line_Calc.st", "2000", "2001")
		}, planAgain, "changed since the plan"},
		{"the file, taken back", func(t *testing.T, _ *lineController, proj string) {
			editProject(t, proj, "Line_Calc.st", "2000", "1000")
		}, planAgain, "changed since the plan"},
		{"another routine", func(t *testing.T, _ *lineController, proj string) {
			editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
		}, planAgain, "changed since the plan"},
		{"no base any more", func(_ *testing.T, _ *lineController, proj string) {
			_ = os.Remove(filepath.Join(proj, deploy.BaseName))
		}, planAgain, "no record of what the controller held"},
		{"a base that does not read", func(t *testing.T, _ *lineController, proj string) {
			_ = os.WriteFile(filepath.Join(proj, deploy.BaseName), []byte("{"), 0o644)
		}, planAgain, "repair it"},
		{"writes refused", manifest("    writes: allowed\n", ""), func(err error) bool { return errors.As(err, new(*deploy.WritesRefusedError)) }, "target.logix.writes"},
		{"another comm path", manifest(lineCommPath, `EmulateEthernet\192.0.2.2`), planAgain, "restart it"},
		{"another logixd", manifest("    writes: allowed\n", "    writes: allowed\n    agent: http://192.0.2.9:8188\n"), func(err error) bool { return errors.As(err, new(*deploy.WritesRefusedError)) }, "192.0.2.9"},
		{"another pinned serial", manifest("    writes: allowed\n", "    writes: allowed\n    serial: 16#0000_0002\n"), planAgain, "was not set for the plan"},
		{"a journal it cannot write", func(t *testing.T, _ *lineController, proj string) {
			if os.Getuid() == 0 {
				t.Skip("root writes anywhere")
			}
			_ = os.MkdirAll(filepath.Join(proj, "journal"), 0o755)
			unwritable(t, proj)
		}, func(err error) bool { return err != nil }, "audit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			f := newLineController(t, up)
			editProject(t, proj, "Line_Calc.st", "1000", "2000")
			plan, said := linePlane(t, f, proj)
			ep, err := plan("Line/Calc")
			if err != nil || ep.Token == "" {
				t.Fatalf("plan: %+v, %v", ep, err)
			}
			c.then(t, f, proj)
			base, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName))
			_, err = sendPlan(ep, said)
			if !c.is(err) || !strings.Contains(err.Error(), c.says) || len(f.imports) != 0 {
				t.Errorf("%d import(s), err = %T %v; want %q", len(f.imports), err, err, c.says)
			}
			if now, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName)); !bytes.Equal(base, now) {
				t.Errorf("the base changed, and nothing was sent:\n%s", now)
			}
			// Refused once, it is not sent by asking again.
			if _, err := sendPlan(ep, said); err == nil || len(f.imports) != 0 {
				t.Errorf("sent again: %d import(s), %v", len(f.imports), err)
			}
		})
	}
}

// Every key of target.logix that says which controller is written to, or how
// that is checked, refuses the push by its name when it is gone or another.
func TestLogixServeRecordedNamesTheKeyThatMoved(t *testing.T) {
	up := splitUpload(t)
	for _, c := range []struct{ name, line, now, says string }{
		{"no host", "    host: 192.0.2.1\n", "", "target.logix.host was taken out since the plan"},
		{"another host", "    host: 192.0.2.1\n", "    host: 192.0.2.7\n", `target.logix.host is "192.0.2.7" now`},
		{"another slot", "    host: 192.0.2.1\n", "    host: 192.0.2.1\n    slot: 3\n", `target.logix.slot is "3" now`},
		{"another port", "    host: 192.0.2.1\n", "    host: 192.0.2.1\n    port: 44819\n", `target.logix.port is "44819" now`},
		{"no agent", "    agent: AGENT\n", "", "target.logix.agent was taken out since the plan"},
		{"no serial", "    serial: 16#00C0_FFEE\n", "", "target.logix.serial was taken out since the plan"},
		{"no comm path", "    comm-path: " + lineCommPath + "\n", "", "comm-path"},
		{"no writes", "    writes: allowed\n", "", "target.logix.writes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			f := newLineController(t, up)
			editProject(t, proj, "nautilus.yaml", "    writes: allowed\n", "    writes: allowed\n    serial: 16#00C0_FFEE\n    agent: "+f.url+"\n")
			editProject(t, proj, "Line_Calc.st", "1000", "2000")
			plan, said := linePlane(t, f, proj)
			ep, err := plan("Line/Calc")
			if err != nil || ep.Token == "" {
				t.Fatalf("plan: %+v, %v", ep, err)
			}
			editProject(t, proj, "nautilus.yaml", strings.Replace(c.line, "AGENT", f.url, 1), c.now)
			if _, err := sendPlan(ep, said); err == nil || !strings.Contains(err.Error(), c.says) || len(f.imports) != 0 {
				t.Errorf("%d import(s), %v; want %q", len(f.imports), err, c.says)
			}
		})
	}
}

// No serial is pinned, and the comm path reaches another controller by the
// send, while target.logix.host still reaches the first, its counters
// unmoved: nothing goes, from the editor or the command line.
func TestLogixOnlineProjectAnotherControllerAtTheCommPath(t *testing.T) {
	up := splitUpload(t)
	t.Run("editor", func(t *testing.T) {
		proj := lineProject(t, up)
		f := newLineController(t, up)
		editProject(t, proj, "Line_Calc.st", "1000", "2000")
		plan, said := linePlane(t, f, proj)
		ep, err := plan("Line/Calc")
		if err != nil || ep.Token == "" {
			t.Fatalf("plan: %+v, %v", ep, err)
		}
		f.serial = 2
		if _, err := sendPlan(ep, said); !errors.As(err, new(*deploy.MismatchError)) || !strings.Contains(err.Error(), "reaches 16#0000_0002 now") || len(f.imports) != 0 {
			t.Errorf("%d import(s), %v", len(f.imports), err)
		}
	})
	t.Run("command line", func(t *testing.T) {
		proj := lineProject(t, up)
		f := newLineController(t, up)
		editProject(t, proj, "Line_Calc.st", "1000", "2000")
		f.onOnline = func(f *lineController) { f.serial = 2 }
		base := readText(t, filepath.Join(proj, deploy.BaseName))
		if _, stderr, code := f.edit(proj); code == 0 || !strings.Contains(stderr, "reaches 16#0000_0002 now") || len(f.imports) != 0 {
			t.Errorf("exit %d, %d import(s):\n%s", code, len(f.imports), stderr)
		}
		if readText(t, filepath.Join(proj, deploy.BaseName)) != base {
			t.Error("the base was told of an edit that did not go")
		}
	})
}

// A controller swapped behind the comm path between the plan and the send is
// not the pinned one.
func TestLogixServeRecordedChecksTheSerialBeforeTheSend(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	f := newLineController(t, up)
	editProject(t, proj, "nautilus.yaml", "    writes: allowed\n", "    writes: allowed\n    serial: 16#00C0_FFEE\n")
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	plan, said := linePlane(t, f, proj)
	ep, err := plan("Line/Calc")
	if err != nil || ep.Token == "" {
		t.Fatalf("plan: %+v, %v", ep, err)
	}
	f.serial = 2
	if _, err := sendPlan(ep, said); !errors.As(err, new(*deploy.MismatchError)) || len(f.imports) != 0 {
		t.Errorf("%d import(s), %v", len(f.imports), err)
	}
	if _, err := plan("Line/Calc"); !errors.As(err, new(*deploy.MismatchError)) {
		t.Errorf("a plan on another controller: %v", err)
	}
}

// A plan is sent once, whatever became of it.
func TestLogixServeRecordedSendsAPlanOnce(t *testing.T) {
	up := splitUpload(t)
	for name, prep := range map[string]func(*lineController){
		"it went": func(*lineController) {},
		"refused": func(f *lineController) {
			f.failImport = `{"ok":false,"error":{"kind":"operation_failed","message":"line 3 does not verify"},"events":[]}`
		},
		"in doubt": func(f *lineController) { f.failUpload = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			proj := lineProject(t, up)
			f := newLineController(t, up)
			editProject(t, proj, "Line_Calc.st", "1000", "2000")
			prep(f)
			plan, said := linePlane(t, f, proj)
			ep, err := plan("Line/Calc")
			if err != nil {
				t.Fatal(err)
			}
			_, err = sendPlan(ep, said)
			if (err == nil) != (name == "it went") {
				t.Errorf("first: %v", err)
			}
			n := len(f.imports)
			if _, err := sendPlan(ep, said); !errors.As(err, new(*deploy.PlanAgainError)) || len(f.imports) != n {
				t.Errorf("second: %d more import(s), %v", len(f.imports)-n, err)
			}
		})
	}
}

// What a plan says when nothing will go.
func TestLogixServeRecordedPlans(t *testing.T) {
	up := splitUpload(t)
	calc := func(t *testing.T, proj string) { editProject(t, proj, "Line_Calc.st", "1000", "2000") }
	for _, c := range []struct {
		name    string
		setup   func(*testing.T, string)
		f       func(*lineController)
		same    bool
		refused []string
	}{
		{name: "nothing changed", same: true},
		{name: "another changed", setup: func(t *testing.T, proj string) { editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(") }, same: true},
		// An INT in an ST routine is not in the online allowlist.
		{name: "a new tag not made online", setup: func(t *testing.T, proj string) {
			editProject(t, proj, "Line_Calc.st", "END_VAR", "END_VAR\nVAR\n  Extra : INT;\nEND_VAR")
			editProject(t, proj, "Line_Calc.st", "1000", "Extra")
		}, refused: []string{"a download is needed", "naut logix deploy --download sends it"}},
		{name: "no base", setup: func(t *testing.T, proj string) { calc(t, proj); _ = os.Remove(filepath.Join(proj, deploy.BaseName)) },
			refused: []string{"no record of what the controller held", "The editor does not overwrite"}},
		{name: "counters that do not read", setup: calc, f: func(f *lineController) { f.reads, f.signalErr = 0, errors.New("timeout") }, refused: []string{"timeout"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := lineProject(t, up)
			if c.setup != nil {
				c.setup(t, proj)
			}
			f := newLineController(t, up)
			if c.f != nil {
				c.f(f)
			}
			plan, said := linePlane(t, f, proj)
			ep, err := plan("Line/Calc")
			if err != nil || ep.Same != c.same || ep.Token != "" || (ep.Refused != "") != (c.refused != nil) {
				t.Fatalf("plan = %+v, %v", ep, err)
			}
			wantAll(t, ep.Refused, c.refused...)
			if _, err := sendPlan(ep, said); err == nil || len(f.imports) != 0 {
				t.Errorf("sent: %d import(s), %v", len(f.imports), err)
			}
		})
	}
}

// A target that does not allow online edits is refused before its controller
// is read, and the refusal is journalled as a one-routine push's is.
func TestLogixServeRecordedPlanNeedsWritesAllowed(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	f := newLineController(t, up)
	editProject(t, proj, "nautilus.yaml", "    writes: allowed\n", "")
	plan, _ := linePlane(t, f, proj)
	if _, err := plan("Line/Calc"); !errors.As(err, new(*deploy.WritesRefusedError)) || f.uploads != 0 {
		t.Errorf("%d upload(s), %v", f.uploads, err)
	}
	if es := journalOf(t, filepath.Join(proj, "journal")); len(es) != 1 || es[0].Result != audit.ResultRefused || es[0].Detail["caller"] != asked.Caller {
		t.Errorf("journal: %+v", es)
	}
}

// An edit in doubt that took: the next plan of the routine finds nothing to
// send, and what was sent becomes the base, as on the command line.
func TestLogixServeRecordedPlanTakesWhatWasSent(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	f := newLineController(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	f.failUpload = 2
	plan, said := linePlane(t, f, proj)
	ep, err := plan("Line/Calc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sendPlan(ep, said); !errors.As(err, new(*deploy.OutcomeUnknownError)) {
		t.Fatalf("send: %v", err)
	}
	if baseOf(t, proj).Routines["Line/Calc"].Sent == nil {
		t.Fatal("the base does not say that the routine was sent")
	}
	if ep, err := plan("Line/Calc"); err != nil || !ep.Same || baseOf(t, proj).Routines["Line/Calc"].Sent != nil {
		t.Errorf("plan = %+v, %v; base %+v", ep, err, baseOf(t, proj).Routines["Line/Calc"])
	}
}

// postLine is one POST /api/logix/deploy: the status and the last line.
func postLine(ctx context.Context, t *testing.T, base string, body map[string]any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/logix/deploy", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var m map[string]any
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &m)
	return res.StatusCode, m
}

func getLine(t *testing.T, base, pou string) (int, map[string]any) {
	t.Helper()
	res, err := http.Get(base + "/api/program?pou=" + pou)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(res.Body).Decode(&m)
	return res.StatusCode, m
}

// End to end, over HTTP: each routine by its PROGRAM name, what an older
// extension sends, and a client that goes away, before the import and after
// it began.
func TestLogixServeRecordedOverHTTP(t *testing.T) {
	host, port, _ := emulateSpec(t, moduleIOController())
	up := splitUpload(t)
	proj := lineProject(t, up)
	f := newLineController(t, up)
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Setenv("NAUTILUS_TOKEN", "")
	base := serveLogix(t, "--host", host, "--port", port, "--poll", "30ms", "--agent", f.url, "--project", proj)
	ctx := context.Background()

	code, first := getLine(t, base, "")
	dirs, _ := first["programs"].([]any)
	if code != 200 || first["planEdits"] != true || first["canDownload"] != false || len(dirs) < 4 {
		t.Fatalf("GET: %d %v", code, first)
	}
	pou := ""
	for _, d := range dirs {
		if e := d.(map[string]any); e["routine"] == "Line/Calc" {
			pou = e["pou"].(string)
		}
	}
	code, info := getLine(t, base, pou)
	if code != 200 || info["routine"] != "Line/Calc" || info["language"] != "st" || info["source"] != readText(t, filepath.Join(proj, "Line_Calc.st")) {
		t.Fatalf("GET ?pou=%s: %d %v", pou, code, info)
	}
	if code, m := getLine(t, base, "Nope"); code != 404 {
		t.Errorf("GET ?pou=Nope: %d %v", code, m)
	}

	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	src := readText(t, filepath.Join(proj, "Line_Calc.st"))
	f.mu.Lock()
	uploads := f.uploads
	f.mu.Unlock()

	// An older extension: the push, with the first routine's hash, and its
	// Push Anyway, without one. Neither reaches the controller, and neither
	// answer is one it offers a button for that would send again.
	for _, body := range []map[string]any{
		{"mode": "online", "source": src, "baseHash": first["hash"]},
		{"mode": "online", "source": src},
	} {
		code, m := postLine(ctx, t, base, body)
		msg, _ := m["error"].(string)
		if code != 409 || !strings.Contains(msg, "Update the Nautilus extension") || strings.Contains(msg, "changed since your base") {
			t.Errorf("%v: %d %v", body, code, m)
		}
	}
	req, _ := http.NewRequest(http.MethodPut, base+"/api/program", strings.NewReader(`{"source":"PROGRAM x END_PROGRAM"}`))
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 409 {
		t.Errorf("PUT: %v %v", res, err)
	}
	if code, m := postLine(ctx, t, base, map[string]any{"mode": "download", "source": src, "confirm": "Line", "plan": "x"}); code != 501 || !strings.Contains(jsonText(m), "naut logix deploy --download") {
		t.Errorf("download: %d %v", code, m)
	}
	if code, m := postLine(ctx, t, base, map[string]any{"mode": "online-plan", "source": src + "\n(* unsaved *)"}); code != 409 || m["saveFirst"] != true {
		t.Errorf("unsaved text: %d %v", code, m)
	}
	f.mu.Lock()
	if f.uploads != uploads || len(f.imports) != 0 {
		t.Errorf("the controller was asked: %d upload(s), %d import(s)", f.uploads-uploads, len(f.imports))
	}
	f.mu.Unlock()

	// wait polls until the plane is free again.
	wait := func() map[string]any {
		t.Helper()
		for i := 0; i < 200; i++ {
			if _, m := getLine(t, base, pou); m["error"] == nil {
				return m
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("the plane stays busy")
		return nil
	}

	// Gone while the plan uploads: nothing is sent and nothing is kept.
	gone, hangUp := context.WithCancel(ctx)
	f.onUpload = func() { hangUp(); time.Sleep(100 * time.Millisecond) }
	postLine(gone, t, base, map[string]any{"mode": "online-plan", "source": src})
	if m := wait(); m["lastEdit"] != nil || len(f.imports) != 0 {
		t.Errorf("after a plan nobody waited for: %v, %d import(s)", m["lastEdit"], len(f.imports))
	}
	f.onUpload = nil

	code, m := postLine(ctx, t, base, map[string]any{"mode": "online-plan", "source": src})
	plan, _ := m["plan"].(map[string]any)
	token, _ := plan["token"].(string)
	if code != 200 || m["event"] != "done" || token == "" || plan["routine"] != "Line/Calc" {
		t.Fatalf("plan: %d %v", code, m)
	}
	// Gone once the import is under way: the edit runs to its end, and GET
	// says how it ended to whoever asks next.
	gone, hangUp = context.WithCancel(ctx)
	f.onImport = func(s string) string { hangUp(); time.Sleep(300 * time.Millisecond); return s }
	postLine(gone, t, base, map[string]any{"mode": "online", "source": src, "plan": token})
	m = wait()
	last, _ := m["lastEdit"].(map[string]any)
	if last["result"] != "ok" || last["plan"] != token || len(f.imports) != 1 || m["source"] != src {
		t.Errorf("after the hang-up: %v, %d import(s)", m, len(f.imports))
	}
	if b := baseOf(t, proj).Routines["Line/Calc"]; b.Sent != nil {
		t.Errorf("the edit is not settled: %+v", b)
	}
	if code, m := postLine(ctx, t, base, map[string]any{"mode": "online", "source": src, "plan": token}); code != 409 || m["planAgain"] != true || len(f.imports) != 1 {
		t.Errorf("the same plan again: %d %v, %d import(s)", code, m, len(f.imports))
	}
}

func jsonText(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// The editor's token names the value a new tag is made with: the plan for
// another initial value has another token, so a plan read at one value never
// sends another.
func TestLogixServeRecordedTokenNamesAMadeTagsValue(t *testing.T) {
	up := splitUpload(t)
	proj := lineProject(t, up)
	f := newLineController(t, up)
	editProject(t, proj, "Line_Ladder.ld", "    T1 : TON;\n", "    T1 : TON;\n    NewD : DINT := 500;\n")
	editProject(t, proj, "Line_Ladder.ld", "END_LD", "\n  RUNG r2\n    LT(NewD, 1) ( Lamp )\nEND_LD")
	captureStdout(t, func() int {
		plan, _ := linePlane(t, f, proj)
		at := func(want string) string {
			t.Helper()
			ep, err := plan("Line/Ladder")
			if err != nil || ep.Token == "" || ep.Refused != "" || !strings.Contains(strings.Join(ep.Lines, "\n"), want) {
				t.Fatalf("plan = %+v, %v", ep, err)
			}
			return ep.Token
		}
		five := at("made by this edit, := 500")
		if again := at("made by this edit, := 500"); again != five {
			t.Errorf("the same plan has another token")
		}
		editProject(t, proj, "Line_Ladder.ld", "NewD : DINT := 500;", "NewD : DINT := 600;")
		if six := at("made by this edit, := 600"); six == five {
			t.Errorf("the plans for 500 and 600 have one token")
		}
		return 0
	})
}
