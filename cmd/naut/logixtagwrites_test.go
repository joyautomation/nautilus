//go:build unix

package main

// #1894: a tag-value write to a running Logix controller goes only where
// the project says target.logix.writes: allowed, to the controller at its
// target.logix.host: naut logix serve's set-value (end to end, the command
// as a user runs it, against the emulator) and naut test --target logix.

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joyautomation/nautilus/audit"
)

// tagWritesProject is DemoLine (demoProject) at host:port, saying
// target.logix.writes: writes ("" for none), with top-level extra lines
// (an audit: section) after it. host "" leaves target.logix.host out.
func tagWritesProject(t *testing.T, dir, host, port, writes, extra string) string {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	for _, name := range []string{"nautilus.yaml", "MainProgram.ld", "demoline_test.yaml"} {
		b, err := os.ReadFile(filepath.Join(demoProject, name))
		if err != nil {
			t.Fatal(err)
		}
		if name == "nautilus.yaml" {
			m := string(b)
			addr := ""
			if host != "" {
				addr = "host: " + host + "\n    port: " + port
			}
			if !strings.Contains(m, "host: 192.0.2.21") {
				t.Fatal("the demo manifest no longer names host 192.0.2.21")
			}
			m = strings.Replace(m, "host: 192.0.2.21", addr, 1)
			if writes != "" {
				m += "    writes: " + writes + "\n"
			}
			b = []byte(m + extra)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// setSpeed POSTs Speed = v to the serve at base and returns the status
// and the answer's body.
func setSpeed(t *testing.T, base string, v float64) (int, string) {
	t.Helper()
	res, err := http.Post(base+"/api/tags", "application/json", bytes.NewBufferString(fmt.Sprintf(`{"name": "Speed", "value": %g}`, v)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestLogixServeTagWritesNeedWritesAllowed(t *testing.T) {
	host, port, em := emulateSpec(t, moduleIOController())
	t.Setenv("NAUTILUS_TOKEN", "")
	// Nothing may reach a logixd.
	t.Setenv("NAUTILUS_LOGIXD_URL", "http://127.0.0.1:1")
	held := func() string { _, v, _ := em.Store.Resolve("Speed"); return fmt.Sprint(v) }
	serve := func(t *testing.T, dir string) string {
		t.Helper()
		return serveLogix(t, "--host", host, "--port", port, "--poll", "30ms", "--project", dir)
	}
	tagWrites := func(t *testing.T, dir string) []audit.Entry {
		t.Helper()
		var out []audit.Entry
		for _, e := range journalOf(t, filepath.Join(dir, "journal")) {
			if e.Action == actionTagWrite {
				out = append(out, e)
			}
		}
		return out
	}

	t.Run("allowed", func(t *testing.T) {
		dir := t.TempDir()
		tagWritesProject(t, dir, host, port, "allowed", auditPathLine(dir))
		base := serve(t, dir)
		if code, body := setSpeed(t, base, 41); code != http.StatusNoContent || held() != "41" {
			t.Fatalf("an allowed write = %d %q, controller holds %s, want 204 and 41", code, body, held())
		}
		es := tagWrites(t, dir)
		if len(es) != 1 || es[0].Result != audit.ResultOK || es[0].Target != "Speed" || fmt.Sprint(es[0].After) != "41" || es[0].User == "" || es[0].Detail["controller"] != "DemoLine" {
			t.Errorf("journal = %+v, want one allowed tag.write of Speed = 41 by someone, on DemoLine", es)
		}
	})

	t.Run("refused", func(t *testing.T) {
		dir := t.TempDir()
		tagWritesProject(t, dir, host, port, "", auditPathLine(dir))
		before := held()
		base := serve(t, dir)
		code, body := setSpeed(t, base, 42)
		want := "refusing a write of Speed to DemoLine at " + host + ":" + port + " slot 0: target.logix.writes is not allowed (the default is refused); nothing sent."
		if code != http.StatusConflict || !strings.HasPrefix(body, want) {
			t.Errorf("a refused write = %d %q, want 409 %q", code, body, want)
		}
		if held() != before {
			t.Errorf("the refused write reached the controller: Speed = %s", held())
		}
		es := tagWrites(t, dir)
		if len(es) != 1 || es[0].Result != audit.ResultRefused || !strings.Contains(fmt.Sprint(es[0].Detail["reason"]), "target.logix.writes is not allowed") {
			t.Errorf("journal = %+v, want one refused tag.write", es)
		}
	})

	// Read again at each write: no restart to close or open it.
	t.Run("flipped while serving", func(t *testing.T) {
		dir := tagWritesProject(t, "", host, port, "allowed", "")
		base := serve(t, dir)
		if code, body := setSpeed(t, base, 43); code != http.StatusNoContent || held() != "43" {
			t.Fatalf("write while allowed = %d %q, controller holds %s", code, body, held())
		}
		tagWritesProject(t, dir, host, port, "refused", "")
		if code, body := setSpeed(t, base, 44); code != http.StatusConflict || held() != "43" {
			t.Errorf("write after the manifest refused writes = %d %q, controller holds %s", code, body, held())
		}
		tagWritesProject(t, dir, host, port, "allowed", "")
		if code, body := setSpeed(t, base, 45); code != http.StatusNoContent || held() != "45" {
			t.Errorf("write after the manifest allowed them again = %d %q, controller holds %s", code, body, held())
		}
	})

	// The setting covers the controller the manifest names only.
	t.Run("another controller", func(t *testing.T) {
		for _, c := range []struct{ name, host, port, want string }{
			{"another port", host, "1", "refusing a write of Speed to DemoLine at " + host + ":" + port + " slot 0: target.logix.host is " + host + ":1 slot 0, and target.logix.writes covers that controller only; nothing sent"},
			{"no host", "", "", "refusing a write of Speed to DemoLine: target.logix.host is not set"},
		} {
			t.Run(c.name, func(t *testing.T) {
				dir := tagWritesProject(t, "", c.host, c.port, "allowed", "")
				before := held()
				base := serve(t, dir)
				if code, body := setSpeed(t, base, 46); code != http.StatusConflict || !strings.HasPrefix(body, c.want) || held() != before {
					t.Errorf("write = %d %q, controller holds %s; want 409 %q and %s", code, body, held(), c.want, before)
				}
			})
		}
	})

	t.Run("no project", func(t *testing.T) {
		before := held()
		base := serveLogix(t, "--host", host, "--port", port, "--poll", "30ms")
		code, body := setSpeed(t, base, 47)
		want := "refusing a write of Speed: this naut logix serve has no project"
		if code != http.StatusConflict || !strings.HasPrefix(body, want) || held() != before {
			t.Errorf("write = %d %q, controller holds %s; want 409 %q and %s", code, body, held(), want, before)
		}
		// Reads still work.
		if len(servedTags(t, base)) == 0 {
			t.Error("a serve without --project served no values")
		}
	})
}

// naut test --target logix writes each input's seed and every given to
// the controller: without target.logix.writes: allowed it is refused
// before the controller is browsed (nothing connects), exits 4 and is
// journalled.
func TestLogixTestTargetNeedsWritesAllowed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var dialled atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			dialled.Add(1)
			c.Close()
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	dir := t.TempDir()
	tagWritesProject(t, dir, host, port, "", auditPathLine(dir))
	liveTarget = nil
	t.Cleanup(func() { liveTarget = nil })
	out, code := captureStderr(t, func() int { return runTest([]string{"--target", "logix", dir}) })
	want := "refusing naut test --target logix on DemoLine, whose tests write tag values (each input's seed and every given) at " + host + ":" + port + " slot 0: target.logix.writes is not allowed (the default is refused); nothing sent."
	if code != 4 || !strings.Contains(out, want) {
		t.Errorf("naut test --target logix = %d\n%s\nwant 4 and %q", code, out, want)
	}
	if n := dialled.Load(); n != 0 {
		t.Errorf("the refused run connected to the controller %d times", n)
	}
	refusedIn(t, dir, actionTagWrite)
}

// The setting covers the controller at target.logix.host, slot and port
// only, compared as addresses: the host's case and spaces aside, port 0
// as 44818.
func TestTagGateComparesTheAddress(t *testing.T) {
	w := writeTarget{controller: "Line", host: "plc1.example", slot: 2, port: 0, writes: true}
	for _, c := range []struct {
		host       string
		slot, port int
		refused    bool
	}{
		{"plc1.example", 2, 0, false},
		{" PLC1.example ", 2, 44818, false},
		{"plc2.example", 2, 0, true},
		{"plc1.example", 0, 0, true},
		{"plc1.example", 2, 44819, true},
	} {
		e := w.tagGate(c.host, c.slot, c.port, "Speed", false)
		if (e != nil) != c.refused {
			t.Errorf("%q slot %d port %d: refusal %v, want refused %v", c.host, c.slot, c.port, e, c.refused)
		}
		if e != nil && !strings.Contains(e.Error(), "target.logix.host is plc1.example slot 2") {
			t.Errorf("%q slot %d port %d: %v, want it to name the manifest's address", c.host, c.slot, c.port, e)
		}
	}
	if e := (writeTarget{host: "plc1.example", slot: 2}).tagGate("plc1.example", 2, 0, "Speed", false); e == nil {
		t.Error("writes refused, the right address: let through")
	}
}

// A set-value whose journal cannot take its entry still goes (a tag write
// is an operator's action, #709), and the entry is kept and written once
// the journal can take it: none is lost.
func TestLogixServeTagWriteJournalDown(t *testing.T) {
	host, port, em := emulateSpec(t, moduleIOController())
	t.Setenv("NAUTILUS_TOKEN", "")
	t.Setenv("NAUTILUS_LOGIXD_URL", "http://127.0.0.1:1")
	held := func() string { _, v, _ := em.Store.Resolve("Speed"); return fmt.Sprint(v) }
	dir := t.TempDir()
	tagWritesProject(t, dir, host, port, "allowed", auditPathLine(dir))
	base := serveLogix(t, "--host", host, "--port", port, "--poll", "30ms", "--project", dir)

	// Another process's journal: its directory is locked while open.
	j, err := audit.OpenFile(filepath.Join(dir, "journal"), audit.FileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []float64{51, 52} {
		if code, body := setSpeed(t, base, v); code != http.StatusNoContent || held() != fmt.Sprint(v) {
			t.Fatalf("a write while the journal is held = %d %q, controller holds %s", code, body, held())
		}
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if code, body := setSpeed(t, base, 53); code != http.StatusNoContent {
		t.Fatalf("a write once the journal is free = %d %q", code, body)
	}
	var got []string
	for _, e := range journalOf(t, filepath.Join(dir, "journal")) {
		if e.Action == actionTagWrite && e.Result == audit.ResultOK {
			got = append(got, fmt.Sprint(e.After))
		}
	}
	if strings.Join(got, ",") != "51,52,53" {
		t.Errorf("journalled writes %v, want 51, 52 and 53 in order", got)
	}
}

// An allowed naut test --target logix run leaves one tag.write entry in
// the journal before it writes anything.
func TestLogixTestTargetAllowedIsJournalled(t *testing.T) {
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
			c.Close()
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	dir := t.TempDir()
	tagWritesProject(t, dir, host, port, "allowed", auditPathLine(dir))
	liveTarget = nil
	t.Cleanup(func() { liveTarget = nil })
	// The fake controller hangs up, so the run fails at the browse: after
	// the entry.
	if out, code := captureStderr(t, func() int { return runTest([]string{"--target", "logix", dir}) }); code == 0 || code == 4 {
		t.Fatalf("naut test against a controller that hangs up = %d\n%s", code, out)
	}
	es := journalOf(t, filepath.Join(dir, "journal"))
	if len(es) != 1 || es[0].Action != actionTagWrite || es[0].Result != audit.ResultOK || es[0].Target != "DemoLine" {
		t.Errorf("journal = %+v, want one allowed tag.write on DemoLine", es)
	}
}
