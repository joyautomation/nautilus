package main

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/audit"
)

const skidL5X = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Skid" ProcessorType="5069-L310ER"/></RSLogix5000Content>`

// runACD is naut logix download with args: what it prints, and its exit code.
func runACD(t *testing.T, args ...string) (out, errOut string, code int) {
	t.Helper()
	out = captureStdout(t, func() int {
		errOut, code = captureStderr(t, func() int { return runLogixDownload(args) })
		return code
	})
	return
}

// keptIn is the one .ACD file under dir, and what it holds.
func keptIn(t *testing.T, dir string) (path, body string) {
	t.Helper()
	found, _ := filepath.Glob(filepath.Join(dir, "*.ACD"))
	if len(found) != 1 {
		t.Fatalf("kept in %s: %v, want one file", dir, found)
	}
	raw, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	return found[0], string(raw)
}

// Without --yes: the plan, the controller's project in a file, and a command
// that runs as printed; nothing sent and nothing journalled. --yes without
// --plan is the same but for its exit code and its refused entry.
func TestLogixDownloadPlansFirst(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the printed command is split as a POSIX shell does")
	}
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	for _, c := range []struct {
		name string
		yes  []string
		code int
	}{
		{"no --yes", nil, 2},
		{"--yes without --plan", []string{"--yes", "--confirm", "Skid"}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.projectL5X = skidL5X, skidL5X
			dir, kept := skidProject(t, "allowed"), filepath.Join(t.TempDir(), "kept here")
			acd := writeTemp(t, "Skid backup.ACD", "x")
			out, errOut, code := runACD(t, append(c.yes, "--agent", url, "--project", dir, "--keep", kept, "--discard-edits", acd)...)
			if code != c.code || sent(f) || !strings.Contains(errOut, "nothing sent") {
				t.Fatalf("exit %d, want %d; sent %v\n%s%s", code, c.code, sent(f), out, errOut)
			}
			was, body := keptIn(t, kept)
			if body != "UPLOADED-FROM-CONTROLLER" || !strings.Contains(out, "what is on the controller now is kept in "+was) {
				t.Errorf("kept %q:\n%s", body, out)
			}
			if fi, err := os.Stat(was); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("the kept file: %v, %v", fi.Mode(), err)
			}
			if c.yes == nil {
				if _, err := os.Stat(filepath.Join(dir, "journal")); err == nil {
					t.Error("a plan opened the journal")
				}
			} else if es := journalOf(t, filepath.Join(dir, "journal")); len(es) != 1 || es[0].Result != audit.ResultRefused {
				t.Errorf("the journal: %+v", es)
			}
			// A script reads the token off the plan's first line, as a deploy's.
			first := regexp.MustCompile(`(?m)^DOWNLOAD to Skid at \S+ \(plan (\S+)\)$`).FindStringSubmatch(out)
			m := regexp.MustCompile(`(?m)^    naut logix download (.*)$`).FindStringSubmatch(errOut)
			if m == nil || first == nil || !strings.Contains(m[1], "--plan "+first[1]+" ") {
				t.Fatalf("no confirming command with the plan's token:\n%s%s", out, errOut)
			}
			if err := os.Remove(was); err != nil {
				t.Fatal(err)
			}
			out, errOut, code = runACD(t, shellWords(t, m[1])...)
			if code != 0 || !sent(f) {
				t.Fatalf("as printed (%s): exit %d, sent %v\n%s%s", m[1], code, sent(f), out, errOut)
			}
			was, _ = keptIn(t, kept)
			if !strings.Contains(out, "what was on the controller before is in "+was) {
				t.Errorf("the result does not say where the old project is:\n%s", out)
			}
			es := journalOf(t, filepath.Join(dir, "journal"))
			if last := es[len(es)-1]; last.Detail["before"] != was || last.Detail["plan"] != first[1] {
				t.Errorf("the entry: %v", last.Detail)
			}
		})
	}
}

// shellWords splits a printed command whose words are bare or single-quoted.
func shellWords(t *testing.T, s string) (out []string) {
	t.Helper()
	for _, w := range regexp.MustCompile(`'[^']*'|\S+`).FindAllString(s, -1) {
		out = append(out, strings.Trim(w, "'"))
	}
	return
}

// What was on the controller is kept before anything is sent, or nothing is.
func TestLogixDownloadKeepsTheControllersProjectFirst(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.projectL5X = skidL5X, skidL5X
	dir := skidProject(t, "allowed")
	args := withACDPlan(t, "--agent", url, "--project", dir, "--yes", "--confirm", "Skid", writeTemp(t, "Skid.ACD", "x"))
	f.failACDGet = true
	_, errOut, code := runACD(t, args...)
	if code == 0 || sent(f) || !strings.Contains(errOut, "could not be kept") || !strings.Contains(errOut, "nothing sent") {
		t.Errorf("the upload not fetched: exit %d, sent %v\n%s", code, sent(f), errOut)
	}
	f.failACDGet = false
	notADir := writeTemp(t, "file", "x")
	_, errOut, code = runACD(t, append([]string{"--keep", notADir}, args...)...)
	if code == 0 || sent(f) || !strings.Contains(errOut, "could not be kept") {
		t.Errorf("nowhere to write it: exit %d, sent %v\n%s", code, sent(f), errOut)
	}
	f.emptyACD = true
	_, errOut, code = runACD(t, args...)
	if code == 0 || sent(f) || !strings.Contains(errOut, "the agent sent an empty file") {
		t.Errorf("an empty copy: exit %d, sent %v\n%s", code, sent(f), errOut)
	}
	f.emptyACD = false
	// In doubt, it says where the old project is.
	f.downloadFails = "the SDK service stopped answering"
	_, errOut, code = runACD(t, args...)
	if code != 1 || !strings.Contains(errOut, "OUTCOME UNKNOWN") || !strings.Contains(errOut, "What was on the controller before is in ") {
		t.Errorf("in doubt: exit %d\n%s", code, errOut)
	}
}

// A controller with no project: planned, confirmed and sent, nothing kept.
func TestLogixDownloadToAnEmptyController(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.noProject, f.projectL5X, f.controllerL5X = true, skidL5X, skidL5X
	args := withACDPlan(t, "--agent", url, "--project", skidProject(t, "allowed"), "--yes", "--confirm", "Skid", writeTemp(t, "Skid.ACD", "x"))
	out, errOut, code := runACD(t, args...)
	if code != 0 || !sent(f) || !strings.Contains(out, "holds no project") || strings.Contains(out, "what was on the controller") || strings.Contains(out, "is kept in") {
		t.Errorf("exit %d, sent %v\n%s%s", code, sent(f), out, errOut)
	}
}

// A controller that stops between the confirmed plan's upload and the send
// is not the one that was confirmed.
func TestLogixDownloadChecksTheModeBeforeTheSend(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.projectL5X = skidL5X, skidL5X
	args := withACDPlan(t, "--agent", url, "--project", skidProject(t, "allowed"), "--yes", "--confirm", "Skid", writeTemp(t, "Skid.ACD", "x"))
	reads := 0
	f.hook = func(r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/mode") {
			if reads++; reads == 2 {
				f.mode = "Program"
			}
		}
	}
	_, errOut, code := runACD(t, args...)
	if code == 0 || sent(f) || !strings.Contains(errOut, "was in Run mode for the plan and is in Program now") {
		t.Errorf("exit %d, sent %v\n%s", code, sent(f), errOut)
	}
}

// --replaces reaches the plan and the command it prints. Where the
// controller's project is kept does not depend on systemd's variables.
func TestLogixDownloadReplacesAnotherProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the printed command is split as a POSIX shell does")
	}
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Setenv("INVOCATION_ID", "1")
	t.Setenv("STATE_DIRECTORY", "/nowhere")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.projectL5X, f.controllerL5X = skidL5X, strings.Replace(skidL5X, `"Skid"`, `"Boiler"`, 1)
	args := []string{"--agent", url, "--project", skidProject(t, "allowed"), writeTemp(t, "Skid.ACD", "x")}
	if _, errOut, code := runACD(t, args...); code != 2 || !strings.Contains(errOut, "pass --replaces Boiler") || strings.Contains(errOut, "--plan ") {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	out, errOut, _ := runACD(t, append([]string{"--replaces", "Boiler"}, args...)...)
	m := regexp.MustCompile(`(?m)^    naut logix download (.*)$`).FindStringSubmatch(errOut)
	if m == nil || !strings.Contains(m[1], " --confirm Boiler ") {
		t.Fatalf("no confirming command:\n%s%s", out, errOut)
	}
	out, errOut, code := runACD(t, shellWords(t, m[1])...)
	if code != 0 || !sent(f) {
		t.Fatalf("as printed (%s): exit %d, sent %v\n%s%s", m[1], code, sent(f), out, errOut)
	}
	// And back, by the command it ends with: the controller is Skid now, and
	// the kept file Boiler's.
	f.projectL5X, f.controllerL5X, f.seen = f.controllerL5X, f.projectL5X, nil
	back := regexp.MustCompile(`(?m)^    naut logix download (.*)$`).FindStringSubmatch(out)
	if back == nil || !strings.Contains(back[1], "--replaces Skid ") {
		t.Fatalf("no way back:\n%s", out)
	}
	out, errOut, code = runACD(t, shellWords(t, back[1])...)
	m = regexp.MustCompile(`(?m)^    naut logix download (.*)$`).FindStringSubmatch(errOut)
	if code != 2 || m == nil {
		t.Fatalf("the plan back (%s): exit %d\n%s%s", back[1], code, out, errOut)
	}
	if out, errOut, code = runACD(t, shellWords(t, m[1])...); code != 0 || !sent(f) {
		t.Errorf("back (%s): exit %d, sent %v\n%s%s", m[1], code, sent(f), out, errOut)
	}
}

// A controller whose mode is not read is taken to run: the command has
// --program-mode, as for one in Run.
func TestLogixDownloadOfAnUnreadMode(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.projectL5X, f.modeUnread = skidL5X, skidL5X, true
	out, errOut, code := runACD(t, "--agent", url, "--project", skidProject(t, "allowed"), writeTemp(t, "Skid.ACD", "x"))
	if code != 2 || !strings.Contains(out, "TAKE IT THAT THE CONTROLLER RUNS") || !strings.Contains(errOut, "--yes --program-mode ") {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
}

// The opt-in covers the controller target.logix names and no other.
func TestLogixDownloadOptInCoversItsController(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	boiler := strings.Replace(skidL5X, `"Skid"`, `"Boiler"`, 1)
	for name, c := range map[string]struct {
		controller string // "" for none
		flags      []string
		says       string
	}{
		"a controller it does not name": {boiler, nil, "the target.logix.downloads opt-in"},
		"the same, --replaces":          {boiler, []string{"--replaces", "Boiler"}, "the target.logix.downloads opt-in"},
		"an empty one":                  {"", nil, "the target.logix.downloads opt-in"},
		"its own, another file":         {skidL5X, nil, "pass --replaces Skid"},
	} {
		t.Run(name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.projectL5X, f.controllerL5X, f.noProject = boiler, c.controller, c.controller == ""
			args := append(c.flags, "--agent", url, "--project", skidProject(t, "allowed"), writeTemp(t, "Boiler.ACD", "x"))
			_, errOut, code := runACD(t, args...)
			if code == 0 || sent(f) || !strings.Contains(errOut, c.says) || strings.Contains(errOut, "--plan ") {
				t.Errorf("exit %d, sent %v\n%s", code, sent(f), errOut)
			}
		})
	}
}

// The controller's project is under its own name whole or not at all.
func TestWriteBefore(t *testing.T) {
	dir := t.TempDir()
	path, err := writeBefore(dir, "p", "Skid", []byte("ACD"))
	if err != nil {
		t.Fatal(err)
	}
	if kept, body := keptIn(t, dir); kept != path || body != "ACD" {
		t.Errorf("kept %s: %q", kept, body)
	}
	// One of that name is never written over, and nothing is left beside it.
	t.Cleanup(func() { beforeClock = time.Now })
	now := time.Now()
	beforeClock = func() time.Time { return now }
	taken := t.TempDir()
	if _, err := writeBefore(taken, "p", "Skid", []byte("first")); err != nil {
		t.Fatal(err)
	}
	if path, err := writeBefore(taken, "p", "Skid", []byte("second")); err == nil || path != "" {
		t.Errorf("written over as %q", path)
	}
	if _, body := keptIn(t, taken); body != "first" {
		t.Errorf("the first one holds %q", body)
	}
	if path, err := writeBefore(t.TempDir(), "p", "Skid", nil); err == nil || path != "" {
		t.Errorf("an empty one is kept as %q", path)
	}
	for _, d := range []string{dir, taken} {
		if left, _ := filepath.Glob(filepath.Join(d, "*.part")); len(left) > 0 {
			t.Errorf("left behind: %v", left)
		}
	}
}
