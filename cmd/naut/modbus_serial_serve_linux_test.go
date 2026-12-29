package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joyautomation/nautilus/modbus"
)

// ptyPair is two serial ports joined by a relay, as socat makes them: what one
// writes the other reads. cut takes both away, as a pulled adapter does.
func ptyPair(t *testing.T) (a, b string, cut func()) {
	t.Helper()
	open := func(path string) *os.File {
		f, err := os.OpenFile(path, os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
		if err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("no pty: %v", err) // never skipped unseen there
			}
			t.Skipf("no pty: %v", err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	var masters, keeps [2]*os.File
	var paths [2]string
	for i := range masters {
		masters[i] = open("/dev/ptmx")
		rc, err := masters[i].SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var n int
		var ioErr error
		if err := rc.Control(func(fd uintptr) {
			if ioErr = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); ioErr == nil {
				n, ioErr = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
			}
		}); err != nil || ioErr != nil {
			t.Fatal(err, ioErr)
		}
		paths[i] = fmt.Sprintf("/dev/pts/%d", n)
		keeps[i] = open(paths[i])
	}
	for i := range masters {
		go func() {
			tmp := make([]byte, 512)
			for {
				n, err := masters[i].Read(tmp)
				if err != nil {
					return
				}
				_, _ = masters[1-i].Write(tmp[:n])
			}
		}()
	}
	return paths[0], paths[1], func() {
		for i := range masters {
			_ = keeps[i].Close()
			_ = masters[i].Close()
		}
	}
}

// The flags that do not go together are refused before anything is opened.
func TestModbusServeSerialFlags(t *testing.T) {
	manifest := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(manifest, []byte("sources:\n  - {id: A, host: 192.0.2.1, unitid: 0}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		code int
		say  string
	}{
		{[]string{"--serial", "/dev/null", "--listen", "127.0.0.1:0"}, 2, "instead of --listen"},
		{[]string{"--baud", "9600"}, 2, "set --serial"},
		{[]string{"--serial", "/dev/null"}, 1, "1..247"},
	} {
		_, stderr, code := captureOutErr(t, func() int {
			return runModbusServe(append([]string{"--manifest", manifest}, c.args...))
		})
		if code != c.code || !strings.Contains(stderr, c.say) {
			t.Errorf("serve %v = %d, %q; want %d with %q", c.args, code, stderr, c.code, c.say)
		}
	}
}

// Our RTU client reads and writes the served port, and serve says so and exits
// when the port is lost rather than sitting on a dead line.
func TestModbusServeSerial(t *testing.T) {
	ours, theirs, cut := ptyPair(t)
	dir := t.TempDir()
	manifest := filepath.Join(dir, "m.yaml")
	if err := os.WriteFile(manifest, []byte(`sources:
  - id: A
    host: 192.0.2.1
    unitid: 3
tags:
  - {name: PV, source: A, table: holding, address: 0, format: int16, writable: true}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(dir, "seed.json")
	if err := os.WriteFile(seed, []byte(`{"PV": -1234}`), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := buildNautCLI(t, dir, nil)
	var out, errOut lockedBuffer
	cmd := exec.Command(bin, "modbus", "serve", "--manifest", manifest, "--values", seed, "--serial", theirs, "--baud", "9600", "--parity", "none")
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	deadline := time.Now().Add(20 * time.Second)
	for !strings.Contains(out.String(), "listening on "+theirs) {
		if time.Now().After(deadline) {
			t.Fatalf("no readiness line:\n%s%s", out.String(), errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	cl, err := modbus.DialSerial(context.Background(), modbus.Source{ID: "t", Serial: ours, Baud: 9600, Parity: "none", UnitID: 3}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	regs, err := cl.ReadRegisters(context.Background(), 3, modbus.TableHolding, 0, 1)
	if err != nil || int16(regs[0]) != -1234 {
		t.Fatalf("read = %v, %v; want the seeded -1234\n%s", regs, err, errOut.String())
	}
	cut()
	select {
	case <-exited:
	case <-time.After(20 * time.Second):
		t.Fatal("serve is still running on a port that is gone")
	}
	if cmd.ProcessState.ExitCode() != 1 || !strings.Contains(errOut.String(), "serial port "+theirs) {
		t.Errorf("exit %d, %q; want 1 naming the port", cmd.ProcessState.ExitCode(), errOut.String())
	}
}
