package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// --listen "" is any free port, not no listener at all (which --serial uses).
func TestModbusServeEmptyListenStillListens(t *testing.T) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "m.yaml")
	if err := os.WriteFile(manifest, []byte("sources:\n  - {id: A, host: 192.0.2.1, unitid: 3}\ntags:\n  - {name: PV, source: A, table: holding, address: 0, format: int16}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out lockedBuffer
	cmd := exec.Command(buildNautCLI(t, dir, nil), "modbus", "serve", "--manifest", manifest, "--listen", "")
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	re := regexp.MustCompile(`listening on (\S+) `)
	deadline := time.Now().Add(20 * time.Second)
	for !re.MatchString(out.String()) {
		if time.Now().After(deadline) {
			t.Fatalf("no readiness line:\n%s", out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	c, err := net.DialTimeout("tcp", re.FindStringSubmatch(out.String())[1], 5*time.Second)
	if err != nil {
		t.Fatalf("nothing listens: %v\n%s", err, out.String())
	}
	_ = c.Close()
}
