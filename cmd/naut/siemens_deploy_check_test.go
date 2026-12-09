package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// deployCheckRun runs `naut siemens deploy` on a project holding program,
// against a server that counts every request. out is what the command
// said on its own streams, errOut what went to the process's stderr
// (where the check's output goes), stdout the process's.
func deployCheckRun(t *testing.T, program string, extra map[string]string, args ...string) (out, errOut, stdout string, code int, requests int32) {
	t.Helper()
	files := map[string]string{"nautilus.yaml": strings.Replace(siemensDeployManifest, "SCAN", "100ms", 1), "main.st": program}
	for k, v := range extra {
		files[k] = v
	}
	dir := writeFiles(t, files)
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	var buf bytes.Buffer
	o := siemensDeployOptions{getenv: func(k string) string {
		return map[string]string{"NAUTILUS_TIAD_TOKEN": "t", "NAUTILUS_SIEMENS_CONFIG_PASSWORD": "Config-Pass-1234", "NAUTILUS_SIEMENS_FULL_ACCESS_PASSWORD": "Full-Pass-1234"}[k]
	}, stdout: &buf, stderr: &buf,
		stdin: strings.NewReader(""), by: "test operator", gitCommit: func(string) string { return "" }, timeout: 5 * time.Second}
	if err := parseSiemensDeployFlags(&o, append(append([]string{"--agent", srv.URL}, args...), dir), &buf); err != nil {
		t.Fatalf("flags: %v\n%s", err, buf.String())
	}
	stdout, _ = capture(t, func() int {
		errOut, code = captureStderr(t, func() int { return siemensDeploy(context.Background(), o) })
		return code
	})
	return buf.String(), errOut, stdout, code, n.Load()
}

// `naut siemens deploy` runs the check `naut check --target siemens`
// runs (#1826): an error refuses by line, and neither tiad nor the CPU is
// contacted, in the build-only, plan and download modes alike.
func TestSiemensDeployRunsCheckFirst(t *testing.T) {
	bad := "PROGRAM main\nVAR x : REAL; END_VAR\nx := Missing;\nEND_PROGRAM\n"
	for _, args := range [][]string{nil, {"--download", "--yes", "--start", "--reset-data"}, {"--download", "--yes", "--dry-run", "--start", "--reset-data"}} {
		out, errOut, _, code, reqs := deployCheckRun(t, bad, nil, args...)
		if code == 0 || !strings.Contains(errOut, "main.st:3") || !strings.Contains(errOut, "nothing written or downloaded") {
			t.Errorf("%v: exit %d\nstderr:\n%s\nout:\n%s", args, code, errOut, out)
		}
		if reqs != 0 {
			t.Errorf("%v: %d request(s) reached the agent for a program check refuses", args, reqs)
		}
	}
}

// A clean program passes the check, which then says so on stderr and
// leaves stdout alone; the deploy goes on to the agent.
func TestSiemensDeployCheckCleanGoesOnAndStaysOffStdout(t *testing.T) {
	out, errOut, stdout, _, reqs := deployCheckRun(t, siemensDeployProgram, nil)
	if !strings.Contains(errOut, "naut check:") || strings.Contains(errOut, "nothing written") {
		t.Errorf("check's summary missing or the deploy refused:\n%s", errOut)
	}
	if strings.Contains(stdout, "naut check") {
		t.Errorf("check's output reached stdout:\n%s", stdout)
	}
	if reqs == 0 {
		t.Errorf("a clean program stopped before the agent: %s", out)
	}
}

// A warning prints and does not block: the deploy goes on to the agent.
func TestSiemensDeployCheckWarningDoesNotBlock(t *testing.T) {
	ld := "PROGRAM Aux\nVAR\n    Start : BOOL;\n    Run : BOOL;\nEND_VAR\nLD\n  RUNG r [ Start | Run ] ( Run )\nEND_LD\nEND_PROGRAM\n"
	out, errOut, _, _, reqs := deployCheckRun(t, siemensDeployProgram, map[string]string{"aux.ld": ld})
	if !strings.Contains(errOut, "[LD005]") || strings.Contains(errOut, "nothing written") {
		t.Errorf("want a warning and no refusal:\n%s", errOut)
	}
	if reqs == 0 {
		t.Errorf("warning-only stopped before the agent: %s", out)
	}
}
