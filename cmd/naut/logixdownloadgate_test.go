package main

import (
	"strings"
	"testing"
)

// --download without --yes works out the plan and prints it, sends
// nothing, and says how to go on: the controller's name typed, and the
// plan's token.
func TestLogixDeployDownloadWithoutYesPrintsThePlan(t *testing.T) {
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = uploadedL5X // controller "Line", no program yet
	dir := writeFiles(t, map[string]string{
		"nautilus.yaml": "name: line\ntasks:\n  - program: Fill.ld\n    scan: 100ms\ntarget:\n  logix:\n    controller: Line\n    agent: " + url +
			"\n    comm-path: AB_ETH-1\\192.0.2.10\n    program: Fill\n    routine: Main\n",
		"Fill.ld": "PROGRAM Fill\nVAR X : BOOL; Y : BOOL; END_VAR\nLD\n  RUNG r X ( Y )\nEND_LD\nEND_PROGRAM\n",
	})
	var errOut string
	var code int
	out := captureStdout(t, func() int {
		errOut, code = captureStderr(t, func() int { return runLogixDeploy([]string{"--agent", url, "--download", dir}) })
		return code
	})
	if code != 2 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	// The options are in the plan's token, so the command it prints
	// repeats them.
	var errRA string
	captureStdout(t, func() int {
		errRA, _ = captureStderr(t, func() int {
			return runLogixDeploy([]string{"--agent", url, "--download", "--run-after", "--reset-values", "--change-modules", dir})
		})
		return 0
	})
	if !strings.Contains(errRA, "--program-mode --reset-values --change-modules --run-after --confirm Line --plan ") {
		t.Errorf("the command printed for --run-after --reset-values --change-modules:\n%s", errRA)
	}
	for _, want := range []string{"DOWNLOAD to Line at AB_ETH-1\\192.0.2.10 (plan ", "mode: Run now → Program", "THE CONTROLLER STOPS"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	for _, want := range []string{"refusing a download without --yes; nothing sent", "--download --yes --program-mode --confirm Line --plan "} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	for _, seen := range f.seen {
		if strings.HasSuffix(seen, "/download") || (strings.HasPrefix(seen, "POST") && strings.HasSuffix(seen, "/mode")) {
			t.Errorf("a plan wrote to the controller: %s", seen)
		}
	}
}

// naut logix download <acd>: the controller's name typed, checked against
// the controller and the project before anything is sent.
func TestLogixDownloadNameGate(t *testing.T) {
	const skid = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Skid" ProcessorType="5069-L310ER"/></RSLogix5000Content>`
	for _, c := range []struct {
		name, controller, project, confirm string
		code                               int
		want                               string
	}{
		{"no confirm", skid, skid, "", 2, "refusing without --confirm"},
		{"wrong name", skid, skid, "skid", 1, `the confirmation "skid" is not the controller's name "Skid"`},
		{"another project", skid, strings.Replace(skid, `Name="Skid"`, `Name="Boiler"`, 1), "Skid", 1, `the controller holds project "Skid", and this file is project "Boiler"`},
		{"another processor", skid, strings.Replace(skid, "5069-L310ER", "5069-L320ER", 1), "Skid", 1, "the controller is a 5069-L310ER, and this project is for a 5069-L320ER"},
		{"the same controller", skid, skid, "Skid", 0, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.projectL5X = c.controller, c.project
			proj := writeTemp(t, "Skid.ACD", "x")
			args := []string{"--agent", url, "--comm-path", `EmulateEthernet\10.0.0.9`, "--project", skidProject(t, "allowed"), "--yes"}
			if c.confirm != "" {
				args = append(args, "--confirm", c.confirm)
			}
			args = append(args, proj)
			if c.code == 0 {
				args = withACDPlan(t, args...)
			}
			var code int
			errOut := ""
			captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int { return runLogixDownload(args) })
				return code
			})
			if code != c.code || !strings.Contains(errOut, c.want) {
				t.Fatalf("exit %d, want %d %q:\n%s", code, c.code, c.want, errOut)
			}
			downloaded := false
			for _, seen := range f.seen {
				downloaded = downloaded || strings.HasSuffix(seen, "/download")
			}
			if downloaded != (c.code == 0) {
				t.Errorf("downloaded = %v; calls %v", downloaded, f.seen)
			}
			if c.confirm == "" && len(f.seen) > 0 {
				t.Errorf("the refusal reached the agent: %v", f.seen)
			}
		})
	}
}

// A download call that fails is in doubt: the controller may hold part
// of the project and be stopped, so it is never reported as a plain
// failure. The SDK's refusal of a plain download to a controller in Run
// changed nothing, and says so plainly.
func TestLogixDownloadFailureIsInDoubt(t *testing.T) {
	const skid = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Skid" ProcessorType="5069-L310ER"/></RSLogix5000Content>`
	for _, c := range []struct {
		name, fails string
		program     bool
		inDoubt     bool
		kind        string // the answer's kind; empty: as Echo answers it
	}{
		{"the SDK broke mid-download", "Could not reach LdSdkService", true, true, ""},
		// #1759: the SDK service died under a plain download. Not the
		// SDK's refusal, so in doubt like any other failure.
		{"the SDK service died, plain download", "the Logix Designer SDK service (LdSdkService) is not running", false, true, ""},
		// The kind decides before the text (Fable on #1766): a fatal
		// answer that quotes the refusal's code is still in doubt.
		{"the SDK service died, quoting the refusal", "the SDK service is not running. SDK: RxE_INVALID_START_STATE", false, true, "sdk_service_stopped"},
		{"refused in Run, program mode asked", "RxE_INVALID_START_STATE", true, true, ""},
		{"refused in Run, plain download", "RxE_INVALID_START_STATE", false, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.projectL5X, f.downloadFails, f.downloadFailKind = skid, skid, c.fails, c.kind
			args := []string{"--agent", url, "--comm-path", `EmulateEthernet\10.0.0.9`, "--project", skidProject(t, "allowed"), "--yes", "--confirm", "Skid"}
			if c.program {
				args = append(args, "--program-mode")
			}
			args = withACDPlan(t, append(args, writeTemp(t, "Skid.ACD", "x"))...)
			var code int
			errOut := ""
			captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int { return runLogixDownload(args) })
				return code
			})
			if code != 1 || !strings.Contains(errOut, c.fails) || strings.Contains(errOut, "OUTCOME UNKNOWN") != c.inDoubt {
				t.Fatalf("exit %d, in doubt want %v:\n%s", code, c.inDoubt, errOut)
			}
			if c.inDoubt && !strings.Contains(errOut, "may hold part or all of Skid.ACD") {
				t.Errorf("no word of what the controller may hold:\n%s", errOut)
			}
		})
	}
}
