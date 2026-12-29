package main

import (
	"os"
	"strings"
	"testing"
)

func TestModbusBrowseSerialFlags(t *testing.T) {
	cases := []struct {
		args []string
		code int
		want string
	}{
		{nil, 2, "--host or --serial is required"},
		{[]string{"--serial", "/dev/ttyUSB0", "--host", "192.0.2.1"}, 2, "instead of --host and --port"},
		{[]string{"--serial", "/dev/ttyUSB0", "--port", "502"}, 2, "instead of --host and --port"},
		{[]string{"--host", "192.0.2.1", "--baud", "9600"}, 2, "a serial line's"},
		{[]string{"--host", "192.0.2.1", "--parity", "none"}, 2, "a serial line's"},
		{[]string{"--host", "192.0.2.1", "--stopbits", "2"}, 2, "a serial line's"},
		{[]string{"--serial", "/dev/ttyUSB0", "--unit", "0"}, 2, "1..247"},
		{[]string{"--serial", "/dev/ttyUSB0", "--unit", "248"}, 2, "1..247"},
		{[]string{"--serial", "/dev/ttyUSB0", "--parity", "mark"}, 1, `parity "mark"`},
		{[]string{"--serial", "/nonexistent/tty"}, 1, "open serial port"},
	}
	for _, c := range cases {
		_, stderr, code := captureOutErr(t, func() int { return runModbusBrowse(c.args) })
		if code != c.code || !strings.Contains(stderr, c.want) {
			t.Errorf("browse %v = %d, %q; want %d with %q", c.args, code, stderr, c.code, c.want)
		}
	}
}

// Against pymodbus on a socat pty pair (the CI job), as
// modbus/foreign_serial_test.go.
func TestForeignModbusBrowseSerial(t *testing.T) {
	port := os.Getenv("NAUTILUS_MODBUS_SIM_SERIAL")
	if port == "" {
		t.Skip("set NAUTILUS_MODBUS_SIM_SERIAL to run the foreign-stack test")
	}
	stdout, stderr, code := captureOutErr(t, func() int {
		return runModbusBrowse([]string{"--serial", port, "--count", "2", "--format", "int16"})
	})
	if code != 0 || !strings.Contains(stdout, "-1234") {
		t.Fatalf("browse = %d\n%s%s", code, stdout, stderr)
	}
	// A unit the sim does not have: silence, and the serial line's hint.
	_, stderr, code = captureOutErr(t, func() int {
		return runModbusBrowse([]string{"--serial", port, "--unit", "9", "--count", "1", "--timeout", "300ms"})
	})
	if code != 1 || !strings.Contains(stderr, "--baud or --parity") {
		t.Fatalf("absent unit: browse = %d, %q; want 1 with the serial hint", code, stderr)
	}
}
