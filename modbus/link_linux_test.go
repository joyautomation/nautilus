//go:build linux

package modbus

import (
	"context"
	"net"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A link's socket gets TCP_USER_TIMEOUT: 10 s, or twice the largest
// request timeout when that is longer.
func TestLinkSetsTCPUserTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	d, err := New(Manifest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		timeout time.Duration
		want    int
	}{{time.Second, 10000}, {8 * time.Second, 16000}} {
		c, err := d.dialLink(context.Background(), ln.Addr().String(), tc.timeout)
		if err != nil {
			t.Fatal(err)
		}
		rc, err := c.nc.(*net.TCPConn).SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var got int
		var gerr error
		rc.Control(func(fd uintptr) { got, gerr = unix.GetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT) })
		c.Close()
		if gerr != nil || got != tc.want {
			t.Errorf("timeout %v: TCP_USER_TIMEOUT %d ms (%v), want %d", tc.timeout, got, gerr, tc.want)
		}
	}
}
