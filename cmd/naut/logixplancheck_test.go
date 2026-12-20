package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/audit"
)

// logixd refuses a deploy's download after naut has stopped the controller:
// the refusal prints the command that puts it back in Run, and that command,
// run as printed, does. The journal says error, not refused (nothing was
// changed): somebody who filters on refused must not miss a stopped
// controller.
func TestLogixDeployRefusedAfterItsStop(t *testing.T) {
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
	f.downloadFails, f.downloadFailKind = "the controller at x is serial 16#0000_0007", "plan_mismatch"
	out, errOut, code := runFlagDeploy(t, dir, args...)
	if code != 1 || f.mode != "Program" {
		t.Fatalf("exit %d, mode %s\n%s%s", code, f.mode, out, errOut)
	}
	for _, want := range []string{"the controller at x is serial 16#0000_0007. Nothing was downloaded", "Line IS STOPPED, with its old program", "put it back in Run"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("the refusal does not say %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, "OUTCOME UNKNOWN") {
		t.Errorf("a refusal reported as in doubt:\n%s", errOut)
	}
	_, end := wantIntentAndOutcome(t, journalOf(t, filepath.Join(dir, "journal")), audit.ResultError, "not downloaded, the controller is stopped")
	if reason, _ := end.Detail["reason"].(string); !strings.Contains(reason, "16#0000_0007") || end.Detail["modeBefore"] != "Run" || end.Detail["modeAfter"] != "Program" {
		t.Errorf("the entry does not say why, and the mode before and after: %v", end.Detail)
	}

	m := regexp.MustCompile(`(?m)^  naut logix mode (.+)$`).FindStringSubmatch(errOut)
	if m == nil {
		t.Fatalf("no command to put it back in Run:\n%s", errOut)
	}
	modeErr, code := captureStderr(t, func() int { return runLogixMode(strings.Fields(m[1])) })
	if code != 0 || f.mode != "Run" {
		t.Errorf("%q, run as printed: exit %d, mode %s\n%s", m[0], code, f.mode, modeErr)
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
