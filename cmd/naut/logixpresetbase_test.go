package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
)

// A one-routine project's preset, judged by its base (ruling-1696), as
// naut logix deploy and naut logix serve run it: a preset tuned on the
// controller is kept and said in one line, and a verified transfer
// records the presets the controller holds at the project's value in
// logix-base.json.

// sdkStopped is an import's answer that the SDK service stopped: in doubt.
var sdkStopped = map[string]any{"kind": "sdk_service_stopped", "fatal": true, "message": "the Logix Designer SDK service (LdSdkService) is not running"}

// timerFillSrc is the Fill program with a timer whose preset is T#2S.
var timerFillSrc = strings.Replace(strings.Replace(fillLadder, "    Step : DINT;\n", "    Step : DINT;\n    d : TON;\n    Done : BOOL;\n", 1), "END_LD", "  RUNG wait Start d:TON(PT := T#2S) ( Done )\nEND_LD", 1)

// timerFillEdited is timerFillSrc with another rung changed.
var timerFillEdited = strings.Replace(timerFillSrc, "RUNG step Start", "RUNG step /Start", 1)

// tuned is a built Line.L5X with d's preset at 7000: an operator's tune.
func tuned(t *testing.T, l5x string) string {
	t.Helper()
	out := strings.Replace(strings.Replace(l5x, "[0,2000,0]", "[0,7000,0]", 1),
		`Name="PRE" DataType="DINT" Radix="Decimal" Value="2000"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="7000"`, 1)
	if out == l5x {
		t.Fatal("no preset of 2000 to tune in the build")
	}
	return out
}

// presetBaseFile is the base's entry for d, "" when the file or the entry
// is not there.
func presetBaseFile(t *testing.T, dir string) string {
	t.Helper()
	b, err := deploy.ReadBase(dir)
	if err != nil {
		t.Fatalf("logix-base.json: %v", err)
	}
	if b == nil {
		return ""
	}
	return b.Settings["Fill.d.PRE"]
}

// timerFillProject is a Fill project with timerFillSrc whose controller
// runs it as built (at, when set, puts d's preset elsewhere) and takes
// an edit to timerFillEdited: after the import the controller holds that
// build, its preset as before the edit.
func timerFillProject(t *testing.T, at func(*testing.T, string) string) (f *fakeLogixd, url, dir string, stop func()) {
	t.Helper()
	edited := builtTimerFill(t, timerFillEdited)
	f, url, stop = newFakeLogixd(t)
	dir = writesFillProject(t, url, "allowed", noExtra)
	writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillSrc})
	runsFill(t, f, url, dir)
	if at != nil {
		f.controllerL5X, edited = at(t, f.controllerL5X), at(t, edited)
	}
	f.hook = func(r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") && f.importFails == nil {
			f.controllerL5X = edited
		}
	}
	return f, url, dir, stop
}

func builtTimerFill(t *testing.T, src string) string {
	t.Helper()
	f, url, stop := newFakeLogixd(t)
	defer stop()
	dir := writesFillProject(t, url, "allowed", noExtra)
	writeFiles2(t, dir, map[string]string{"Fill.ld": src})
	runsFill(t, f, url, dir)
	return f.controllerL5X
}

func deployOnline(t *testing.T, url, dir string, args ...string) (out, errOut string, code int) {
	t.Helper()
	out = captureStdout(t, func() int {
		errOut, code = captureStderr(t, func() int {
			return runLogixDeploy(append(append([]string{"--agent", url}, args...), dir))
		})
		return code
	})
	return out, errOut, code
}

func TestLogixDeployOnlineJudgesAPresetByTheBase(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	withBase := func(t *testing.T, dir, pre string) {
		b := deploy.NewBase()
		b.Settings["Fill.d.PRE"] = pre
		if err := b.Write(dir); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a verified edit records the preset", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code != 0 || !imported(f) {
			t.Fatalf("exit %d, imported %v\n%s%s", code, imported(f), out, errOut)
		}
		if got := presetBaseFile(t, dir); got != "2000" {
			t.Errorf("the base holds d at %q, want 2000\n%s", got, out)
		}
		if !strings.Contains(out, "wrote "+filepath.Join(dir, deploy.BaseName)+": the presets the controller holds at the project's value; commit it") {
			t.Errorf("no line says the base was written:\n%s", out)
		}
	})

	t.Run("tuned on the controller, kept", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, tuned)
		defer stop()
		withBase(t, dir, "2000")
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		// Without a mode, it says an online edit would go.
		out, errOut, code := deployOnline(t, url, dir)
		if code != 0 || !strings.Contains(out, "can go as an online edit") || !strings.Contains(out, "d.PRE: tuned on the controller, from 2000 to 7000") {
			t.Errorf("preview: exit %d\n%s%s", code, out, errOut)
		}
		for i := 1; i <= 2; i++ {
			out, errOut, code = deployOnline(t, url, dir, "--online")
			if code != 0 || !imported(f) {
				t.Fatalf("edit %d: exit %d, imported %v\n%s%s", i, code, imported(f), out, errOut)
			}
			if n := strings.Count(out, "d.PRE: tuned on the controller, from 2000 to 7000: the online edit keeps the controller's value"); n != 1 {
				t.Errorf("edit %d: the kept tune is said %d times, want once:\n%s", i, n, out)
			}
			if got := presetBaseFile(t, dir); got != "2000" {
				t.Errorf("edit %d: the base holds d at %q, want 2000 still: a kept tune never becomes the base", i, got)
			}
			if i == 2 {
				break
			}
			// The next edit sends the other rung back.
			src := timerFillSrc
			writeFiles2(t, dir, map[string]string{"Fill.ld": src})
			f.hook = func(r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
					f.controllerL5X = tuned(t, builtTimerFill(t, src))
				}
			}
			f.seen = nil
		}
	})

	for _, c := range []struct {
		name, base, src, want string
		tune                  bool
	}{
		{name: "changed in the source", base: "2000", src: strings.Replace(timerFillEdited, "T#2S", "T#9S", 1),
			want: "d.PRE: 2000 on the controller, 9000 in the project"},
		{name: "changed on both sides", base: "2000", tune: true, src: strings.Replace(timerFillEdited, "T#2S", "T#9S", 1),
			want: "d.PRE: changed on both sides since it was 2000: 7000 on the controller, 9000 in the project"},
		{name: "no base", tune: true, src: timerFillEdited, want: "d.PRE: 7000 on the controller, 2000 in the project"},
		{name: "no entry", base: "-", tune: true, src: timerFillEdited, want: "d.PRE: 7000 on the controller, 2000 in the project"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var at func(*testing.T, string) string
			if c.tune {
				at = tuned
			}
			f, url, dir, stop := timerFillProject(t, at)
			defer stop()
			switch c.base {
			case "":
			case "-":
				if err := deploy.NewBase().Write(dir); err != nil {
					t.Fatal(err)
				}
			default:
				withBase(t, dir, c.base)
			}
			before, _ := os.ReadFile(filepath.Join(dir, deploy.BaseName))
			writeFiles2(t, dir, map[string]string{"Fill.ld": c.src})
			out, errOut, code := deployOnline(t, url, dir, "--online")
			if code != 1 || imported(f) || !strings.Contains(errOut, c.want) || !strings.Contains(errOut, "naut logix deploy --download prints the plan") {
				t.Errorf("exit %d, imported %v; want a refusal with %q\n%s%s", code, imported(f), c.want, out, errOut)
			}
			if after, _ := os.ReadFile(filepath.Join(dir, deploy.BaseName)); string(after) != string(before) {
				t.Errorf("a refused edit changed the base:\n%s", after)
			}
		})
	}

	t.Run("an edit that states no preset clears the record", func(t *testing.T) {
		// d stays declared, its rung goes: no literal preset is left.
		noRung := strings.Replace(timerFillSrc, "  RUNG wait Start d:TON(PT := T#2S) ( Done )\n", "", 1)
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		edited := builtTimerFill(t, noRung)
		f.hook = func(r *http.Request) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
				f.controllerL5X = edited
			}
		}
		withBase(t, dir, "2000")
		writeFiles2(t, dir, map[string]string{"Fill.ld": noRung})
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code != 0 || !imported(f) {
			t.Fatalf("exit %d\n%s%s", code, out, errOut)
		}
		b, err := deploy.ReadBase(dir)
		if err != nil || b == nil || len(b.Settings) != 0 {
			t.Errorf("the base after it: %+v, %v; want no preset", b, err)
		}
	})

	t.Run("a failed transfer writes nothing", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		f.importFails = sdkRefused
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		if _, _, code := deployOnline(t, url, dir, "--online"); code == 0 {
			t.Fatal("exit 0 for a refused import")
		}
		if _, err := os.Stat(filepath.Join(dir, deploy.BaseName)); !os.IsNotExist(err) {
			t.Errorf("a failed transfer wrote the base: %v", err)
		}
	})

	// A transfer in doubt (review of #1973): the controller may now run
	// logic, a MOVE, that set d's preset. The record is cleared, so the
	// next online edit refuses the difference instead of keeping the
	// MOVE's value as "tuned on the controller".
	for _, c := range []struct {
		name string
		args []string
		src  string // what is sent
		fail func(f *fakeLogixd)
		// ctrl is what the controller runs after it: it took the
		// transfer, and d's preset is not the record's.
		ctrl func(t *testing.T, built string) string
		want string // the refusal of the online edit after it
	}{
		// Its logic (a MOVE, an HMI) set d to 7000.
		{name: "an online edit in doubt clears the record", args: []string{"--online"}, src: timerFillEdited,
			fail: func(f *fakeLogixd) { f.importFails = sdkStopped },
			ctrl: tuned, want: "d.PRE: 7000 on the controller, 2000 in the project"},
		// It holds the 9000 the download sent.
		{name: "a download in doubt clears the record", args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line"},
			src:  strings.Replace(timerFillEdited, "T#2S", "T#9S", 1),
			fail: func(f *fakeLogixd) { f.mode, f.downloadFails = "Program", "the controller dropped the connection" },
			ctrl: func(_ *testing.T, built string) string { return built }, want: "d.PRE: 9000 on the controller, 2000 in the project"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			// A download confirmed by flags needs an audit path.
			dir := writesFillProject(t, url, "allowed", withDownloads(auditPathLine))
			writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillSrc})
			runsFill(t, f, url, dir)
			withBase(t, dir, "2000")
			c.fail(f)
			writeFiles2(t, dir, map[string]string{"Fill.ld": c.src})
			args := c.args
			if args[0] == "--download" {
				args = withPlan(t, dir, append(slices.Clone(args), "--agent", url)...)
			}
			out, errOut, code := deployOnline(t, url, dir, args...)
			if code != 1 || !strings.Contains(errOut, "OUTCOME UNKNOWN") {
				t.Fatalf("exit %d; want a transfer in doubt\n%s%s", code, out, errOut)
			}
			b, err := deploy.ReadBase(dir)
			if err != nil || b == nil || len(b.Settings) != 0 {
				t.Errorf("the base after it: %+v, %v; want it there, with no preset", b, err)
			}
			if !strings.Contains(out, "the preset record in "+filepath.Join(dir, deploy.BaseName)+" was cleared: the transfer is in doubt") {
				t.Errorf("no line says the record was cleared:\n%s", out)
			}
			// The controller took it; the source is put back and an
			// online edit tried.
			f.importFails, f.downloadFails, f.mode = nil, "", "Run"
			f.controllerL5X, f.seen = c.ctrl(t, builtTimerFill(t, c.src)), nil
			writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillSrc})
			out, errOut, code = deployOnline(t, url, dir, "--online")
			if code != 1 || imported(f) || !strings.Contains(errOut, c.want) {
				t.Errorf("after it: exit %d, imported %v; want the difference refused\n%s%s", code, imported(f), out, errOut)
			}
		})
	}

	t.Run("an unreadable base is not written over", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		writeFiles2(t, dir, map[string]string{deploy.BaseName: "not json", "Fill.ld": timerFillEdited})
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code != 0 || !imported(f) {
			t.Fatalf("exit %d\n%s%s", code, out, errOut)
		}
		if raw, _ := os.ReadFile(filepath.Join(dir, deploy.BaseName)); string(raw) != "not json" {
			t.Errorf("the unreadable base was written over:\n%s", raw)
		}
		if !strings.Contains(errOut, "logix-base.json is not updated with the presets the controller holds") {
			t.Errorf("no warning says the base was not updated:\n%s", errOut)
		}
	})
}

// The editor's online edit judges and records as the command does.
func TestLogixServeOnlineEditJudgesAPresetByTheBase(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, dir, stop := timerFillProject(t, nil)
	defer stop()
	run := func(src string) (string, error) {
		var lines []string
		var err error
		captureStderr(t, func() int {
			pl, release := servePlane(t, dir, url)
			defer release()
			_, err = pl.Deploy(context.Background(), src, func(l string) { lines = append(lines, l) })
			return 0
		})
		return strings.Join(lines, "\n"), err
	}
	// A verified edit records d at the project's value.
	if out, err := run(timerFillEdited); err != nil || !imported(f) {
		t.Fatalf("edit 1: %v\n%s", err, out)
	}
	if got := presetBaseFile(t, dir); got != "2000" {
		t.Fatalf("the base holds d at %q after a verified edit, want 2000", got)
	}
	// An operator tunes it; the next edit keeps it, and says so.
	f.controllerL5X = tuned(t, f.controllerL5X)
	f.hook = func(r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
			f.controllerL5X = tuned(t, builtTimerFill(t, timerFillSrc))
		}
	}
	f.seen = nil
	out, err := run(timerFillSrc)
	if err != nil || !imported(f) || !strings.Contains(out, "d.PRE: tuned on the controller, from 2000 to 7000: the online edit keeps the controller's value") {
		t.Fatalf("edit 2: %v, imported %v\n%s", err, imported(f), out)
	}
	if got := presetBaseFile(t, dir); got != "2000" {
		t.Errorf("the base holds d at %q after a kept tune, want 2000", got)
	}
	// Changed in the source too: refused, naming both.
	f.seen = nil
	if _, err := run(strings.Replace(timerFillEdited, "T#2S", "T#9S", 1)); err == nil || imported(f) || !strings.Contains(err.Error(), "changed on both sides since it was 2000: 7000 on the controller, 9000 in the project") {
		t.Errorf("edit 3: %v, imported %v; want a refusal naming both", err, imported(f))
	}
}

// The editor's online edit in doubt clears the record (review of #1973).
func TestLogixServeOnlineEditInDoubtClearsTheRecord(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, dir, stop := timerFillProject(t, nil)
	defer stop()
	b := deploy.NewBase()
	b.Settings["Fill.d.PRE"] = "2000"
	if err := b.Write(dir); err != nil {
		t.Fatal(err)
	}
	run := func(src string) (string, error) {
		var lines []string
		var err error
		captureStderr(t, func() int {
			pl, release := servePlane(t, dir, url)
			defer release()
			_, err = pl.Deploy(context.Background(), src, func(l string) { lines = append(lines, l) })
			return 0
		})
		return strings.Join(lines, "\n"), err
	}
	f.importFails = sdkStopped
	if out, err := run(timerFillEdited); err == nil || !strings.Contains(err.Error(), "OUTCOME UNKNOWN") {
		t.Fatalf("err = %v; want the edit in doubt\n%s", err, out)
	}
	if got := presetBaseFile(t, dir); got != "" {
		t.Errorf("the base holds d at %q after an edit in doubt, want no entry", got)
	}
	f.importFails, f.seen = nil, nil
	f.controllerL5X = tuned(t, builtTimerFill(t, timerFillEdited))
	if _, err := run(timerFillSrc); err == nil || imported(f) || !strings.Contains(err.Error(), "d.PRE: 7000 on the controller, 2000 in the project") {
		t.Errorf("after it: %v, imported %v; want the difference refused", err, imported(f))
	}
}

// The editor's download records the presets it verified on the
// controller; one that fails writes nothing.
func TestLogixServeDownloadRecordsItsPresets(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	built := builtTimerFill(t, timerFillSrc)
	for _, c := range []struct {
		name  string
		fails string
		base  bool // a record of d at 2000 before it
		want  string
	}{
		{name: "verified", want: "2000"},
		{name: "failed", fails: "the controller refused the download"},
		{name: "in doubt over a record", fails: "the controller dropped the connection", base: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			dir := writesFillProject(t, url, "allowed", withDownloads(noExtra))
			writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillSrc})
			f.controllerL5X, f.mode = tuned(t, built), "Program"
			f.downloadFails = c.fails
			if c.base {
				b := deploy.NewBase()
				b.Settings["Fill.d.PRE"] = "2000"
				if err := b.Write(dir); err != nil {
					t.Fatal(err)
				}
			}
			f.hook = func(r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/download") && c.fails == "" {
					f.controllerL5X = built
				}
			}
			var err error
			captureStderr(t, func() int {
				pl, release := servePlane(t, dir, url)
				defer release()
				_, err = pl.Download(context.Background(), timerFillSrc, facade.DownloadOptions{ProgramMode: true, Confirm: "Line"}, func(string) {})
				return 0
			})
			if (err == nil) != (c.fails == "") {
				t.Fatalf("err = %v", err)
			}
			if got := presetBaseFile(t, dir); got != c.want {
				t.Errorf("the base holds d at %q, want %q", got, c.want)
			}
			if _, err := os.Stat(filepath.Join(dir, deploy.BaseName)); (c.base || c.want != "") == os.IsNotExist(err) {
				t.Errorf("the base is there: %v, want %v", !os.IsNotExist(err), c.base || c.want != "")
			}
		})
	}
}

// A download's plan judges no preset by the base: the download puts the
// project's back, so it never says a tune is kept.
func TestLogixServeDownloadPlanKeepsNoTune(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	dir := writesFillProject(t, url, "allowed", withDownloads(noExtra))
	writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
	b := deploy.NewBase()
	b.Settings["Fill.d.PRE"] = "2000"
	if err := b.Write(dir); err != nil {
		t.Fatal(err)
	}
	f.controllerL5X, f.mode = tuned(t, builtTimerFill(t, timerFillSrc)), "Run"
	var lines []string
	var err error
	captureStderr(t, func() int {
		pl, release := servePlane(t, dir, url)
		defer release()
		_, err = pl.Plan(context.Background(), timerFillEdited, facade.DownloadOptions{ProgramMode: true}, func(l string) { lines = append(lines, l) })
		return 0
	})
	out := strings.Join(lines, "\n")
	if err != nil || strings.Contains(out, "keeps the controller's value") || !strings.Contains(out, "d.PRE: 7000 on the controller, 2000 in the project") {
		t.Errorf("plan: %v\n%s", err, out)
	}
}
