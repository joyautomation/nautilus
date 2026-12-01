//go:build !linux

package modbus

import (
	"net"
	"time"
)

// setUserTimeout is Linux's TCP_USER_TIMEOUT; elsewhere the keepalive and
// the request timeouts are what notice a cut link.
func setUserTimeout(*net.TCPConn, time.Duration) error { return nil }
