package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// logixd refuses a deploy's download after naut has stopped the controller:
// where the controller is still as naut left it, the refusal prints the
// command that puts it back in Run, and that command, run as printed, does.
// The journal says error, not refused (nothing was changed): somebody who
// filters on refused must not miss a stopped controller.
func TestLogixDeployRefusedAfterItsStop(t *testing.T) {
	for _, tc := range []struct {
		name, why string
		differs   []string
		says      []string
		outcome   string
		left      any // the mode after, in the journal
	}{
		{"another file", "another file than the plan's", []string{"file"},
			[]string{"Line IS STOPPED, with its old program", "put it back in Run:\n  naut logix mode --yes run "}, "not downloaded, the controller is stopped", "Program"},
		{"it runs again", "the controller runs, and naut expects it stopped", []string{"run state"},
			[]string{"Line answered that it runs", "Read its mode before anything else:\n  naut logix mode "}, "not downloaded, after naut had stopped the controller", nil},
		{"another controller", "the controller at x is serial 16#0000_0007", []string{"serial"},
			[]string{"may be another one than the plan's, Line", "Look at both"}, "not downloaded, after naut had stopped the controller", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, agent, stop := newFakeLogixd(t)
			defer stop()
			t.Setenv("NAUTILUS_LOGIXD_URL", agent)
			f.controllerL5X, f.mode = emptyLine, "Run"
			dir := flagProject(t, agent, "allowed")
			manifest := filepath.Join(dir, "nautilus.yaml")
			raw, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(manifest, []byte(strings.Replace(string(raw), "    downloads: allowed\n", "    downloads: allowed\n    writes: allowed\n", 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			args := withPlan(t, dir, "--download", "--yes", "--program-mode", "--confirm", "Line")
			f.downloadFails, f.downloadFailKind, f.downloadDiffers = tc.why, "plan_mismatch", tc.differs
			out, errOut, code := runFlagDeploy(t, dir, args...)
			if code != 1 || f.mode != "Program" {
				t.Fatalf("exit %d, mode %s\n%s%s", code, f.mode, out, errOut)
			}
			for _, want := range append([]string{tc.why + ". Nothing was downloaded"}, tc.says...) {
				if !strings.Contains(errOut, want) {
					t.Errorf("the refusal does not say %q:\n%s", want, errOut)
				}
			}
			if strings.Contains(errOut, "OUTCOME UNKNOWN") {
				t.Errorf("a refusal reported as in doubt:\n%s", errOut)
			}
			_, end := wantIntentAndOutcome(t, journalOf(t, filepath.Join(dir, "journal")), audit.ResultError, tc.outcome)
			if reason, _ := end.Detail["reason"].(string); !strings.Contains(reason, tc.why) || end.Detail["modeBefore"] != "Run" || end.Detail["modeAfter"] != tc.left {
				t.Errorf("the entry does not say why, and the modes: %v", end.Detail)
			}

			m := regexp.MustCompile(`(?m)^  naut logix mode (.+)$`).FindStringSubmatch(errOut)
			if tc.differs[0] == "serial" {
				if m != nil {
					t.Errorf("prints %q, and another controller may answer it", m[0])
				}
				return
			}
			if m == nil {
				t.Fatalf("no command:\n%s", errOut)
			}
			want := "Program" // read only
			if tc.left != nil {
				want = "Run"
			}
			modeErr, code := captureStderr(t, func() int { return runLogixMode(strings.Fields(m[1])) })
			if code != 0 || f.mode != want {
				t.Errorf("%q, run as printed: exit %d, mode %s\n%s", m[0], code, f.mode, modeErr)
			}
		})
	}
}

// The commands a refusal prints repeat what was typed. A token is asked
// for, never printed.
func TestLogixModeCommand(t *testing.T) {
	for _, tc := range []struct {
		typed typedArgs
		run   bool
		want  string
	}{
		{typedArgs{}, true, "naut logix mode --yes run ./plant"},
		{typedArgs{agent: "http://u:secret@192.0.2.9:8188", tokenFile: "/etc/logixd.token"}, false, "naut logix mode --agent http://192.0.2.9:8188 --token-file /etc/logixd.token ./plant"},
		{typedArgs{token: true}, true, "naut logix mode --yes run ./plant\n  Add logixd's token (--token-file <file>, or NAUTILUS_LOGIXD_TOKEN): it is not printed."},
	} {
		if got := modeCommand("./plant", tc.typed, tc.run); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.typed, got, tc.want)
		}
	}
	// The editor's, whose serve was started with a token.
	p := &logixProject{dir: "./plant"}
	o := sessionOptions(logixd.New("http://192.0.2.9:8188", "s3cret-token"), p, nil)
	for _, cmd := range []string{o.RunCommand, o.ModeCommand} {
		if !strings.Contains(cmd, "Add logixd's token") || strings.Contains(cmd, "s3cret") {
			t.Errorf("the editor's command: %q", cmd)
		}
	}
}

// Refused at naut's stop, the controller runs on: nothing to put back.
func TestLogixDeployRefusedAtItsStop(t *testing.T) {
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	t.Setenv("NAUTILUS_LOGIXD_URL", agent)
	f.controllerL5X, f.mode = emptyLine, "Run"
	dir := flagProject(t, agent, "allowed")
	args := withPlan(t, dir, "--download", "--yes", "--program-mode", "--confirm", "Line")
	f.modeSetFails = map[string]any{"kind": "plan_mismatch", "message": "another controller", "fatal": false}
	_, errOut, code := runFlagDeploy(t, dir, args...)
	if code != 1 || f.mode != "Run" || !strings.Contains(errOut, "download refused, the controller not changed: another controller") || strings.Contains(errOut, "STOPPED") {
		t.Errorf("exit %d, mode %s\n%s", code, f.mode, errOut)
	}
	wantIntentAndOutcome(t, journalOf(t, filepath.Join(dir, "journal")), audit.ResultRefused, outcomeRefused)
}

// naut logix download stops and downloads in one call, so a refusal there
// changed nothing: refused, never in doubt.
func TestLogixDownloadRefusedByTheAgentsCheck(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.projectL5X = skidL5X, skidL5X
	dir := skidProject(t, "allowed")
	args := withACDPlan(t, "--agent", url, "--project", dir, "--yes", "--confirm", "Skid", writeTemp(t, "Skid.ACD", "x"))
	f.downloadFails, f.downloadFailKind = "another controller", "plan_mismatch"
	_, errOut, code := runACD(t, args...)
	if code == 0 || !strings.Contains(errOut, "download refused, the controller not changed: another controller") || strings.Contains(errOut, "OUTCOME UNKNOWN") {
		t.Errorf("exit %d\n%s", code, errOut)
	}
	wantIntentAndOutcome(t, journalOf(t, filepath.Join(dir, "journal")), audit.ResultRefused, outcomeRefused)
	// Taken by an agent that does not say what it compared: the output says so.
	f.downloadFails, f.downloadFailKind = "", ""
	out, errOut, code := runACD(t, args...)
	if code != 0 || !strings.Contains(out, "\nNOT CHECKED by this logixd right before the download") {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
}
