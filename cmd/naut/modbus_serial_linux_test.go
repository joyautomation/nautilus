package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// serialDevice is a pty with an RTU device on the far end: unit 1 answers a
// read of two holding registers with FB2E D431, every other unit is silent.
// It returns the port's path.
func serialDevice(t *testing.T) string {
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
	master := open("/dev/ptmx")
	rc, err := master.SyscallConn()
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
	path := fmt.Sprintf("/dev/pts/%d", n)
	open(path) // held, so the master does not fail between the port's opens
	go func() {
		var buf []byte
		tmp := make([]byte, 64)
		for {
			got, err := master.Read(tmp)
			if err != nil {
				return
			}
			for buf = append(buf, tmp[:got]...); len(buf) >= 8; buf = buf[8:] {
				if buf[0] != 1 {
					continue
				}
				// The CRC is pymodbus's: modbus/foreign_serial_test.go is
				// what checks ours against a foreign one.
				_, _ = master.Write([]byte{1, 3, 4, 0xFB, 0x2E, 0xD4, 0x31, 0x35, 0xCA})
			}
		}
	}()
	return path
}

func TestModbusBrowseSerialReadsAPort(t *testing.T) {
	port := serialDevice(t)
	stdout, stderr, code := captureOutErr(t, func() int {
		return runModbusBrowse([]string{"--serial", port, "--count", "2", "--format", "int16"})
	})
	if code != 0 || !strings.Contains(stdout, "-1234") {
		t.Fatalf("browse = %d\n%s%s", code, stdout, stderr)
	}
	// A silent unit: the serial line's hint.
	_, stderr, code = captureOutErr(t, func() int {
		return runModbusBrowse([]string{"--serial", port, "--unit", "9", "--count", "1", "--timeout", "300ms"})
	})
	if code != 1 || !strings.Contains(stderr, "--baud or --parity") {
		t.Errorf("silent unit: browse = %d, %q; want 1 with the serial hint", code, stderr)
	}
}
