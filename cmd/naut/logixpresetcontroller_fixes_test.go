package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
)

func writeBaseOf(t *testing.T, dir, controller string, settings map[string]string) {
	t.Helper()
	b := deploy.NewBase()
	b.Controller = controller
	for k, v := range settings {
		b.Settings[k] = v
	}
	if err := b.Write(dir); err != nil {
		t.Fatal(err)
	}
}

// The way out the line names runs on a one-routine project: the plain
// restamp, and the next online edit keeps the tune.
func TestLogixBaseRestampsAOneRoutineProject(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, dir, stop := timerFillProject(t, tuned)
	defer stop()
	writeBaseOf(t, dir, "Elsewhere", map[string]string{"Fill.d.PRE": "2000"})
	writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
	out, errOut, code := deployOnline(t, url, dir, "--online")
	if code == 0 || !strings.Contains(out+errOut, "naut logix base --controller Line --from UPLOAD.L5X") {
		t.Fatalf("exit %d, no line naming the command:\n%s%s", code, out, errOut)
	}
	up := filepath.Join(t.TempDir(), "UPLOAD.L5X")
	if err := os.WriteFile(up, []byte(f.controllerL5X), 0o644); err != nil {
		t.Fatal(err)
	}
	var cout string
	cerr, ccode := captureStderr(t, func() int {
		code := 0
		cout = captureStdout(t, func() int {
			code = runLogixBase([]string{"--controller", "Line", "--from", up, "--project", dir})
			return code
		})
		return code
	})
	if ccode != 0 || !strings.Contains(cout, "vouches for 1 preset(s) at controller \"Line\"") {
		t.Fatalf("exit %d:\n%s%s", ccode, cout, cerr)
	}
	if got := presetBaseController(t, dir); got != "Line" || presetBaseFile(t, dir) != "2000" {
		t.Fatalf("the base names %q and holds d at %q, want Line and 2000", got, presetBaseFile(t, dir))
	}
	// the other forms stay refused there
	_, ecode := captureStderr(t, func() int {
		return runLogixBase([]string{"--accept", "Fill.d.PRE", "--from", up, "--project", dir})
	})
	if ecode != 2 {
		t.Errorf("--accept exit %d on a one-routine project, want 2", ecode)
	}
	f.seen = nil
	out, errOut, code = deployOnline(t, url, dir, "--online")
	if code != 0 || !imported(f) || !strings.Contains(out+errOut, "tuned on the controller") {
		t.Fatalf("the tune is not kept after the restamp: exit %d\n%s%s", code, out, errOut)
	}
}

// A record that names no controller is not stamped while a kept tune is in
// it, and is stamped when every entry was read from this controller.
func TestLogixUnnamedRecordIsStampedOnlyWhenEveryEntryWasRead(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	for _, c := range []struct {
		name  string
		tuned bool
		want  string
	}{{"a kept tune", true, ""}, {"no kept tune", false, "Line"}} {
		t.Run(c.name, func(t *testing.T) {
			var at func(*testing.T, string) string
			if c.tuned {
				at = tuned
			}
			f, url, dir, stop := timerFillProject(t, at)
			defer stop()
			writeBaseOf(t, dir, "", map[string]string{"Fill.d.PRE": "2000"})
			writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
			out, errOut, code := deployOnline(t, url, dir, "--online")
			if code != 0 || !imported(f) {
				t.Fatalf("exit %d\n%s%s", code, out, errOut)
			}
			if got := presetBaseController(t, dir); got != c.want {
				t.Errorf("the base names %q, want %q", got, c.want)
			}
		})
	}
}

// A change of the name alone, with the same values, is written.
func TestLogixStampAloneIsWritten(t *testing.T) {
	dir := t.TempDir()
	writeBaseOf(t, dir, "", map[string]string{"Fill.d.PRE": "2000"})
	rep := &deploy.Report{Verified: true, HeldPresets: map[string]string{"Fill.d.PRE": "2000"}, PresetController: "Line", PresetProcessor: "1756-L85E"}
	line, warn := holdPresets(dir, rep, nil)
	if warn != "" || !strings.Contains(line, "wrote ") {
		t.Fatalf("line %q warning %q", line, warn)
	}
	if got := presetBaseController(t, dir); got != "Line" || presetBaseFile(t, dir) != "2000" {
		t.Errorf("the base names %q and holds d at %q, want Line and 2000", got, presetBaseFile(t, dir))
	}
}

// A record with no entries says nothing at another controller.
func TestLogixClearedRecordOfAnotherControllerSaysNothing(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, dir, stop := timerFillProject(t, nil)
	defer stop()
	writeBaseOf(t, dir, "Elsewhere", nil)
	writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
	out, errOut, code := deployOnline(t, url, dir, "--online")
	if code != 0 || !imported(f) {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	if strings.Contains(out+errOut, "not believed") {
		t.Errorf("a record with no entries printed the line:\n%s%s", out, errOut)
	}
	if got := presetBaseController(t, dir); got != "Line" {
		t.Errorf("the base names %q, want Line", got)
	}
}

// Serve says the same line as the command.
func TestLogixServeSaysTheLineOfAnotherControllersRecord(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	_, url, dir, stop := timerFillProject(t, tuned)
	defer stop()
	writeBaseOf(t, dir, "Elsewhere", map[string]string{"Fill.d.PRE": "2000"})
	var prog []string
	captureStderr(t, func() int {
		pl, release := servePlane(t, dir, url)
		defer release()
		_, _ = pl.Deploy(context.Background(), timerFillEdited, func(s string) { prog = append(prog, s) })
		return 0
	})
	if all := strings.Join(prog, "\n"); !strings.Contains(all, `records presets of controller "Elsewhere"`) || !strings.Contains(all, "naut logix base --controller Line --from UPLOAD.L5X") {
		t.Errorf("serve did not say the line:\n%s", all)
	}
}
