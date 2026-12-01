package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runBanner starts `naut run` on files, waits until its tag API answers and
// returns the banner (stdout so far).
func runBanner(t *testing.T, bin string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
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
	api := apiAddrFromBanner(t, out.String, exited, errOut.String)
	waitAPI(t, api, exited, errOut.String)
	return strings.Join(strings.Fields(out.String()), " ") // unwrapped
}

// OPC-028: with opcua.anonymous-writes on and something writable, the naut
// run banner says so (#1568: the text was in the claim, not in a test).
func TestNautRunBannerSaysAnonymousWritesOn(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the CLI")
	}
	bin := buildNautCLI(t, t.TempDir(), nil)
	project := func(writable string) map[string]string {
		return map[string]string{
			"nautilus.yaml": "name: anon\ntasks:\n  - program: main.st\n    scan: 50ms\ntags:\n  - { name: X, role: state, init: 1 }\n" +
				"server:\n  addr: \"127.0.0.1:0\"\nopcua:\n  endpoint: \"opc.tcp://127.0.0.1:0\"\n  anonymous-writes: true\n" + writable,
			"main.st": "PROGRAM Main\nVAR_EXTERNAL\n  X : DINT;\nEND_VAR\n  X := X + 1;\nEND_PROGRAM\n",
		}
	}
	if b := runBanner(t, bin, project("  writable: [X]\n")); !strings.Contains(b, "opc ua on opc.tcp://") || !strings.Contains(b, "(anonymous writes on)") {
		t.Errorf("banner with a writable tag: %q, want it to say (anonymous writes on)", b)
	}
	if b := runBanner(t, bin, project("")); strings.Contains(b, "anonymous writes") {
		t.Errorf("banner with nothing writable: %q, want no anonymous-writes note (it opens nothing)", b)
	}
}
