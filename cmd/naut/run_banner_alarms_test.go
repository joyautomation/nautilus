package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The naut run banner counts the project's alarms, not naut's own
// (nautilus.*): one declared alarm is "1 alarm" (#1568: it read "3 alarms").
func TestNautRunBannerCountsTheProjectsAlarms(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the CLI")
	}
	bin := buildNautCLI(t, t.TempDir(), nil)
	dir := t.TempDir()
	for name, body := range map[string]string{
		"nautilus.yaml": "name: al\ntasks:\n  - program: main.st\n    scan: 50ms\ntags:\n  - { name: X, role: state, init: 1 }\n  - { name: Hi, role: state, type: BOOL }\n" +
			"alarms:\n  defs:\n    - { id: hi, tag: Hi }\nserver:\n  addr: \"127.0.0.1:0\"\n",
		"main.st": "PROGRAM Main\nVAR_EXTERNAL\n  X : DINT;\nEND_VAR\n  X := X + 1;\nEND_PROGRAM\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(bin, "run")
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "NAUTILUS_ADDR=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var out, errOut lockedBuffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-exited })
	waitAPI(t, apiAddrFromBanner(t, out.String, exited, errOut.String), exited, errOut.String)
	if b := strings.Join(strings.Fields(out.String()), " "); !strings.Contains(b, "— 1 alarm —") {
		t.Errorf("banner %q, want it to count the one declared alarm (— 1 alarm —)", b)
	}
}
