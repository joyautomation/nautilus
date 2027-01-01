// run_noapi_test.go: a tag API that cannot listen, for a reason other than
// another process holding the address, does not stop naut run from a
// project: it says so and goes on without it. A redundant controller
// refuses to start instead.

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A documentation address (RFC 5737): no box holds it, so the bind fails
// with something other than "in use".
const unheldAddr = "NAUTILUS_ADDR=192.0.2.1:18080"

func TestNautRunRedundantRefusesWithoutATagAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("builds naut")
	}
	bin := buildNautCLI(t, t.TempDir(), nil)
	dir := t.TempDir()
	for file, body := range map[string]string{
		"nautilus.yaml": "name: noapi\ntasks:\n  - program: main.st\n    scan: 20ms\nredundancy: {}\n",
		"main.st":       "PROGRAM Main\nEND_PROGRAM\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "run")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), unheldAddr)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("naut run: %v, want exit 1\n%s", err, out)
	}
	if !strings.Contains(string(out), "does not start without its tag API") {
		t.Errorf("the refusal does not say why:\n%s", out)
	}
	// Refused before it joined: no banner, and no election to report.
	if said := string(out); strings.Contains(said, "Ctrl+C to stop") || strings.Contains(said, "leader") {
		t.Errorf("it went past the bind:\n%s", said)
	}
}

func TestNautRunGoesOnWithoutATagAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("builds naut")
	}
	if goruntime.GOOS == "windows" {
		t.Skip("SIGINT")
	}
	bin := buildNautCLI(t, t.TempDir(), nil)
	for name, args := range map[string][]string{"run": {"run"}, "sim-only": {"run", "--sim-only"}} {
		t.Run(name, func(t *testing.T) {
			dir, state := t.TempDir(), t.TempDir()
			for file, body := range map[string]string{
				"nautilus.yaml": "name: noapi\ntasks:\n  - program: main.st\n    scan: 20ms\ntags:\n  - { name: X, role: state, type: DINT, init: 0, retain: true }\nretain: {}\n",
				"main.st":       "PROGRAM Main\nVAR_EXTERNAL\n  X : DINT;\nEND_VAR\n  X := X + 1;\nEND_PROGRAM\n",
			} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if name == "sim-only" { // or its state goes with it
				args = append(args, "--state-dir", state)
			}
			cmd := exec.Command(bin, args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), unheldAddr, "STATE_DIRECTORY="+state, "XDG_STATE_HOME="+state)
			var stdout, stderr lockedBuffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			t.Cleanup(func() { _ = cmd.Process.Kill() })

			said := func() string { return stdout.String() + stderr.String() }
			for end := time.Now().Add(20 * time.Second); !strings.Contains(said(), "Ctrl+C to stop"); time.Sleep(20 * time.Millisecond) {
				select {
				case err := <-done:
					t.Fatalf("naut run ended (%v):\n%s", err, said())
				default:
				}
				if time.Now().After(end) {
					t.Fatalf("no banner:\n%s", said())
				}
			}
			if !strings.Contains(said(), "(continuing without it)") {
				t.Errorf("the failed bind is not said:\n%s", said())
			}
			if strings.Contains(said(), "tag API on http") {
				t.Errorf("the banner names a tag API:\n%s", said())
			}
			time.Sleep(time.Second)
			if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("naut run: %v\n%s", err, said())
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("naut run did not stop:\n%s", said())
			}

			// The scans kept running: the last save has counted them.
			var saved []byte
			for _, root := range []string{dir, state} {
				_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
					if err == nil && d.Name() == "retain.json" {
						saved, _ = os.ReadFile(p)
					}
					return nil
				})
			}
			m := regexp.MustCompile(`"X"[^0-9]*([0-9]+)`).FindSubmatch(saved)
			if m == nil {
				t.Fatalf("no retained X in %q\n%s", saved, said())
			}
			if n, _ := strconv.Atoi(string(m[1])); n < 10 {
				t.Errorf("X = %d after a second of 20ms scans", n)
			}
		})
	}
}
