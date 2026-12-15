package main

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// naut check --render=false runs nothing from the project and connects to
// nothing. Two tests hold that: the packages check reads a project with may
// not import os/exec at all, and a run over real projects (their drivers and
// peers pointed at a listener the test owns) sees no connection and starts
// no browser. The first cannot prove "no socket", the second cannot prove "no
// process" in the code it does not reach: together they are the guarantee
// machine-output.md states.

func TestCheckLibrariesDoNotImportOSExec(t *testing.T) {
	for _, root := range []string{"../../internal/hmibuild", "../../internal/project", "../../runtime", "../../lang", "../../io", "../../internal/stproject"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, perr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if perr != nil {
				return perr
			}
			for _, im := range f.Imports {
				if im.Path.Value == `"os/exec"` {
					t.Errorf("%s imports os/exec: naut check --render=false must start no process", path)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

var (
	reIPv4    = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	reLoopPrt = regexp.MustCompile(`127\.0\.0\.1:\d+`)
	reURLHost = regexp.MustCompile(`(https?|opc\.tcp|tcp|ssl|mqtt)://[^/\s"',}]+`)
	rePortKey = regexp.MustCompile(`(?m)\bport:\s*\d+`)
)

// pointAtListener rewrites every address a project's files name to the
// test's own listener.
func pointAtListener(t *testing.T, dir string, port int) {
	t.Helper()
	p := strconv.Itoa(port)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".yaml", ".yml":
		default:
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		s := reIPv4.ReplaceAllString(string(b), "127.0.0.1")
		s = reURLHost.ReplaceAllString(s, "${1}://127.0.0.1:"+p)
		s = reLoopPrt.ReplaceAllString(s, "127.0.0.1:"+p)
		s = rePortKey.ReplaceAllString(s, "port: "+p)
		return os.WriteFile(path, []byte(s), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func copyForNoNet(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		return os.WriteFile(filepath.Join(to, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCheckRenderOffStartsNoProcessAndOpensNoConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var conns atomic.Int64
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	// The sentinel works: a dial is counted.
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	for i := 0; i < 200 && conns.Load() == 0; i++ {
		net.Dial("tcp", "127.0.0.1:1") // yield
	}
	if conns.Load() != 1 {
		t.Fatalf("the listener did not count a dial: %d", conns.Load())
	}
	conns.Store(0)

	// A browser that leaves a mark if it is ever started.
	marker := filepath.Join(t.TempDir(), "started")
	script := filepath.Join(t.TempDir(), "browser.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NAUT_BROWSER", script)

	// Every example that names an address: Modbus and OPC UA clients, EtherNet/IP,
	// SNMP, Prometheus, Sparkplug edge and host, an Optomux and a PLCnext target,
	// and the ones with an HMI app.
	ran := 0
	for _, ex := range []string{"bin-fill", "batch-skid", "it-rack", "epic-bench", "plcnext-bench", "lift-station", "remote-fleet/sites/well-1", "remote-fleet/scada", "go-sdk", "device-library"} {
		src := filepath.Join("../../examples", ex)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		dir := filepath.Join(t.TempDir(), ex)
		copyForNoNet(t, src, dir)
		pointAtListener(t, dir, port)
		var code int
		out := captureStdout(t, func() int { code = runCheck([]string{"--json", "-render=false", dir}); return code })
		var r checkReport
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%s: not JSON (exit %d): %v", ex, code, err)
		}
		if r.Render != renderOff && r.Render != renderNoHMI {
			t.Errorf("%s: render = %q, want off or no-hmi", ex, r.Render)
		}
		ran++
	}
	if ran < 5 {
		t.Fatalf("only %d examples ran", ran)
	}
	if n := conns.Load(); n != 0 {
		t.Errorf("naut check --render=false made %d connection(s) to a project's address", n)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("naut check --render=false started a browser")
	}
}

// With render on, the browser is a child process that must never hold the real
// stdout: whatever it prints, the JSON is naut's alone. A browser that cannot
// start leaves "render": "no-browser" and exit 0 (a machine without one).
func TestCheckRenderOnChildGetsNoStdoutAndNoBrowserIsSaid(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("needs /proc")
	}
	tmp := t.TempDir()
	fds := filepath.Join(tmp, "fds")
	script := filepath.Join(tmp, "browser.sh")
	body := "#!/bin/sh\nls -l /proc/self/fd > " + fds + " 2>&1\necho '{\"schema\":1,\"errors\":0,\"forged\":true}'\necho FORGED >&2\nexit 1\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NAUT_BROWSER", script)
	dir := filepath.Join(tmp, "p")
	copyForNoNet(t, "../../examples/lift-station", dir)
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{"--json", dir}); return code })
	if strings.Contains(out, "forged") || strings.Contains(out, "FORGED") {
		t.Fatalf("the browser's output reached the verdict:\n%s", out)
	}
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, out)
	}
	if code != 0 || r.Render != renderNoBrowser {
		t.Errorf("code=%d render=%q, want 0 and no-browser: %+v", code, r.Render, r.Diagnostics)
	}
	got, err := os.ReadFile(fds)
	if err != nil {
		t.Fatal(err)
	}
	// 0, 1 and 2, and the directory handle ls itself holds: nothing inherited.
	if n := strings.Count(string(got), "\n"); n > 5 {
		t.Errorf("the browser inherited descriptors:\n%s", got)
	}
	if strings.Contains(string(got), "pipe:") && strings.Count(string(got), "pipe:") > 1 {
		t.Errorf("the browser holds more than its own stderr pipe:\n%s", got)
	}
}
