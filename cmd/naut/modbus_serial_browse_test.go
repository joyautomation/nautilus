package main

import (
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
