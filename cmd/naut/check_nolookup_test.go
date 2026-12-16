package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// naut check decides without looking a name up: a host name in a project's
// files is the project's to choose, and a lookup is a query that leaves the
// machine. The resolver is swapped for one that counts (and answers nothing):
// every name the check could see is a name that must not reach it.
func TestCheckMakesNoNameLookup(t *testing.T) {
	var lookups atomic.Int64
	old := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		lookups.Add(1)
		return nil, errors.New("no network in this test")
	}}
	defer func() { net.DefaultResolver = old }()

	// the sentinel: a lookup of a name is counted
	_, _ = net.LookupIP("sentinel-probe.invalid")
	if lookups.Load() == 0 {
		t.Skip("this machine answers a name without the resolver's dial (no way to count a lookup)")
	}
	lookups.Store(0)

	dir := t.TempDir()
	for name, body := range map[string]string{
		"nautilus.yaml": `name: sink
server:
  addr: "srv-probe.invalid:8080"
  historian: "http://hist-probe.invalid:8081"
tasks: [{ program: main.st, scan: 100ms }]
tags:
  - { name: Go, role: setpoint, type: BOOL, init: false }
opcua:
  endpoint: opc.tcp://opc-probe.invalid:4840
  anonymous-writes: true
  writable: [Go]
alarms:
  channels:
    webhook: { url: "https://hook-probe.invalid/page", header: Authorization }
`,
		"main.st": "PROGRAM Main\nEND_PROGRAM\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{"--json", "-render=false", dir}); return code })
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("not JSON (exit %d): %v\n%s", code, err, out)
	}
	if n := lookups.Load(); n != 0 {
		t.Errorf("naut check looked a name up %d time(s)", n)
	}
	// a name that is not an address counts as reachable from outside
	found := false
	for _, d := range r.Diagnostics {
		found = found || strings.Contains(d.Message, "listens beyond loopback")
	}
	if !found {
		t.Errorf("the anonymous-writes warning should say beyond loopback for a host name: %+v", r.Diagnostics)
	}
}
