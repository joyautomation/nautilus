package main

import (
	"encoding/json"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
)

// naut check --render=false runs nothing from the project and connects to
// nothing. What holds that, and what it proves: a run over real projects
// (their drivers and peers pointed at a listener the test owns) sees no
// connection and starts no browser (this file); the file-level list of what
// can start a process (check_reach_test.go) makes a new such file a decision a
// person reads; no name is looked up (check_nolookup_test.go). They are checks
// and a list, not a proof that no path reaches a process or a socket.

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

// copyForNoNet copies an example as a fresh clone has it: without the ignored
// build output a developer's checkout collects. A stale hmi/build would be
// taken as the project's prebuilt screen, and nothing would be built.
func copyForNoNet(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		if d.IsDir() {
			switch {
			case d.Name() == "node_modules", d.Name() == ".git", d.Name() == ".naut", d.Name() == ".svelte-kit",
				d.Name() == "build" && filepath.Base(filepath.Dir(path)) == "hmi":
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

// A checkout where an example's screen was once built by hand: the copy the
// render tests work on still has naut build it from source.
func TestCopyForNoNetLeavesStaleScreenBuilds(t *testing.T) {
	stale := t.TempDir()
	copyForNoNet(t, "../../examples/lift-station", stale)
	for _, name := range []string{"hmi/build/index.html", ".naut/hmi/index.html", "hmi/.svelte-kit/x"} {
		p := filepath.Join(stale, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("<!doctype html>stale"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	copyForNoNet(t, stale, dir)
	proj, err := project.Load(os.DirFS(dir), project.ManifestName)
	if err != nil {
		t.Fatal(err)
	}
	if hmiSource(proj) == "" {
		t.Error("the copy of a checkout with a stale build has no screen source to build")
	}
	for _, gone := range []string{"hmi/build", ".naut", "hmi/.svelte-kit"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(gone))); err == nil {
			t.Errorf("%s was copied", gone)
		}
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

	// Examples that name an address: Modbus and OPC UA clients (bin-fill),
	// SNMP (it-rack), a PLCnext target, a Sparkplug edge and host
	// (remote-fleet), and a Go-embedded project (go-sdk).
	ran := 0
	for _, ex := range []string{"bin-fill", "it-rack", "plcnext-bench", "remote-fleet/sites/well-1", "remote-fleet/scada", "go-sdk"} {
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
	leaked := leakedDescriptors(t)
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
	// Nothing the browser holds above 2 may be naut's doing. A descriptor
	// this process already held without close-on-exec (a CI runner leaks two
	// pipes into its test processes) passes through to every child; those are
	// allowed by number and target, and nothing else is.
	for _, line := range strings.Split(strings.TrimSpace(string(got)), "\n") {
		i := strings.Index(line, " -> ")
		if i < 0 {
			continue // "total 0"
		}
		fdn, target := line[strings.LastIndex(line[:i], " ")+1:i], line[i+4:]
		if n, err := strconv.Atoi(fdn); err != nil || n <= 2 {
			continue
		}
		if want, ok := leaked[fdn]; ok && want == target {
			continue
		}
		if strings.HasPrefix(target, "/proc/") && strings.HasSuffix(target, "/fd") {
			continue // the directory handle ls itself holds
		}
		t.Errorf("the browser inherited descriptor %s -> %s that this process did not already leak:\n%s", fdn, target, got)
	}
}

// leakedDescriptors are the descriptors above 2 this process holds without
// close-on-exec: number to target, as /proc shows them.
func leakedDescriptors(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		n, err := strconv.Atoi(e.Name())
		if err != nil || n <= 2 {
			continue
		}
		info, err := os.ReadFile("/proc/self/fdinfo/" + e.Name())
		if err != nil {
			continue // closed since (the directory handle of this read)
		}
		var flags int64 = -1
		for _, l := range strings.Split(string(info), "\n") {
			if v, ok := strings.CutPrefix(l, "flags:"); ok {
				flags, _ = strconv.ParseInt(strings.TrimSpace(v), 8, 64)
			}
		}
		if flags >= 0 && flags&0o2000000 == 0 { // O_CLOEXEC
			if tg, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil {
				out[e.Name()] = tg
			}
		}
	}
	return out
}
