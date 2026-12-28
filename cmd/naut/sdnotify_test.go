package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/alarm"
)

// The heartbeat follows the last liveness verdict, and only a recent one.
func TestLiveWatch(t *testing.T) {
	w := &liveWatch{stale: 8 * time.Second}
	t0 := time.Unix(1000, 0)
	if ok, why := w.live(t0); ok || !strings.Contains(why, "no liveness check") {
		t.Fatalf("before any check: %v %q, want not live", ok, why)
	}
	var verdict error
	h := w.wrap(func(time.Time, time.Duration) error { return verdict })
	h(t0, time.Second)
	if ok, _ := w.live(t0.Add(time.Second)); !ok {
		t.Fatal("a live verdict a second ago must read live")
	}
	if ok, why := w.live(t0.Add(9 * time.Second)); ok || !strings.Contains(why, "no liveness check for 9s") {
		t.Fatalf("a verdict older than stale: %v %q, want not live", ok, why)
	}
	verdict = errors.New("runtime: scans are not completing: task main")
	h(t0.Add(10*time.Second), time.Second)
	if ok, why := w.live(t0.Add(10 * time.Second)); ok || why != verdict.Error() {
		t.Fatalf("a stuck verdict: %v %q, want not live with its reason", ok, why)
	}
}

// notifySocket is a stand-in for systemd's notification socket: it keeps
// every datagram naut sends, with when it came.
type notifySocket struct {
	path string
	mu   sync.Mutex
	msgs []notifyMsg
}

type notifyMsg struct {
	at   time.Time
	text string
}

func newNotifySocket(t *testing.T) *notifySocket {
	t.Helper()
	// A short directory: a unix socket path has a ~108-byte limit, and a
	// test's TempDir can exceed it.
	dir, err := os.MkdirTemp("", "sdn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := &notifySocket{path: filepath.Join(dir, "notify")}
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: s.path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := c.Read(buf)
			if err != nil {
				return
			}
			s.mu.Lock()
			s.msgs = append(s.msgs, notifyMsg{time.Now(), string(buf[:n])})
			s.mu.Unlock()
		}
	}()
	return s
}

func (s *notifySocket) all() []notifyMsg {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]notifyMsg(nil), s.msgs...)
}

// wait waits for a message containing want and returns when it came.
func (s *notifySocket) wait(t *testing.T, want string, within time.Duration) time.Time {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		for _, m := range s.all() {
			if strings.Contains(m.text, want) {
				return m.at
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no %q within %v; got %v", want, within, s.all())
	return time.Time{}
}

func (s *notifySocket) count(want string, after time.Time) int {
	n := 0
	for _, m := range s.all() {
		if m.at.After(after) && strings.Contains(m.text, want) {
			n++
		}
	}
	return n
}

// The wait startSystemdNotify returns lasts until STOPPING=1 has gone, also
// when the stop finds the notifier busy (#1569).
func TestStartSystemdNotifyWaitSendsStopping(t *testing.T) {
	if goruntime.GOOS != "linux" {
		t.Skip("systemd")
	}
	sock := newNotifySocket(t)
	n := &notifier{addr: &net.UnixAddr{Name: sock.path, Net: "unixgram"}}
	ctx, cancel := context.WithCancel(context.Background())
	asked := make(chan struct{})
	var once sync.Once
	wait := startSystemdNotify(ctx, n, nil, func() bool {
		once.Do(func() { // busy once, well inside the wait's cap
			close(asked)
			time.Sleep(700 * time.Millisecond)
		})
		return false
	})
	<-asked
	cancel()
	wait()
	// Sent by now; the margin, well under the 700 ms, is for the reader.
	sock.wait(t, "STOPPING=1", 200*time.Millisecond)
}

// naut run under a Type=notify unit with WatchdogSec=: READY=1 after the
// first scan, a heartbeat while the scans are live, none once a scan
// hangs (so systemd would kill and restart it), and STOPPING=1 on an
// orderly stop. The hang is real: a nested loop the program enters when
// the Hang setpoint is written, which never finishes in test time.
func TestNautRunSystemdNotify(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the CLI")
	}
	if goruntime.GOOS != "linux" {
		t.Skip("systemd")
	}
	bin := buildNautCLI(t, t.TempDir(), nil)

	start := func(t *testing.T, sock *notifySocket, watchdog time.Duration) (*exec.Cmd, string, chan struct{}) {
		dir := t.TempDir()
		addr := "127.0.0.1:0" // the banner names the port (nautrun_addr_test.go)
		files := map[string]string{
			"nautilus.yaml": `name: sdnotify
tasks:
  - program: main.st
    scan: 10ms
tags:
  - { name: Hang, role: setpoint, init: false }
  - { name: Count, role: state, init: 0 }
server:
  addr: "` + addr + `"
alarms:
  oncall:
    rosters:
      - { id: ops, members: [alice] }
  escalation:
    - id: system
      match: { class: system }
      levels:
        - { after: 0s, notify: [roster:ops], via: [log] }
`,
			"main.st": `PROGRAM Main
VAR_EXTERNAL
  Hang : BOOL;
  Count : DINT;
END_VAR
VAR
  i, j : DINT;
END_VAR
Count := Count + 1;
IF Hang THEN
  FOR i := 1 TO 1000000 DO
    FOR j := 1 TO 1000000 DO
      Count := Count + 1;
    END_FOR;
  END_FOR;
END_IF;
END_PROGRAM
`,
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(bin, "run")
		cmd.Dir = dir
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "NAUTILUS_ADDR=") && !strings.HasPrefix(kv, "NOTIFY_SOCKET=") && !strings.HasPrefix(kv, "WATCHDOG_") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "NOTIFY_SOCKET="+sock.path, fmt.Sprintf("WATCHDOG_USEC=%d", watchdog.Microseconds()))
		stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
		cmd.Stdout, cmd.Stderr = stdout, stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		exited := make(chan struct{})
		go func() { cmd.Wait(); close(exited) }()
		t.Cleanup(func() {
			cmd.Process.Kill()
			<-exited
			if t.Failed() {
				t.Logf("stderr:\n%s", stderr.String())
			}
		})
		addr = apiAddrFromBanner(t, stdout.String, exited, stderr.String)
		return cmd, addr, exited
	}

	// WatchdogSec=1s: a heartbeat every 500 ms. Shorter than minWatchdog,
	// so naut warns; it keeps the test short.
	const short = time.Second
	hang := func(t *testing.T, addr string) time.Time {
		t.Helper()
		res, err := http.Post("http://"+addr+"/api/tags", "application/json",
			bytes.NewBufferString(`{"name": "Hang", "value": true}`))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode/100 != 2 {
			t.Fatalf("write Hang: %s", res.Status)
		}
		return time.Now()
	}

	t.Run("ready, heartbeat, stopping", func(t *testing.T) {
		t.Parallel()
		sock := newNotifySocket(t)
		cmd, _, exited := start(t, sock, short)
		ready := sock.wait(t, "READY=1", 30*time.Second)
		sock.wait(t, "WATCHDOG=1", 3*time.Second)
		time.Sleep(2 * time.Second)
		if n := sock.count("WATCHDOG=1", ready); n < 3 {
			t.Fatalf("%d heartbeats in the 2 s after READY at 500 ms intervals, want at least 3", n)
		}
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			t.Fatal("naut run did not exit on SIGTERM")
		}
		sock.wait(t, "STOPPING=1", time.Second)
	})

	t.Run("a hung scan withholds the heartbeat", func(t *testing.T) {
		t.Parallel()
		sock := newNotifySocket(t)
		_, addr, _ := start(t, sock, short)
		sock.wait(t, "READY=1", 30*time.Second)
		sock.wait(t, "WATCHDOG=1", 3*time.Second)
		hung := hang(t, addr)
		// The stall is found a lease (4 s) or so after the scan began.
		quiet := sock.wait(t, "STATUS=scans not live", 15*time.Second)
		t.Logf("heartbeat withheld %v after the hang began", quiet.Sub(hung).Round(time.Millisecond))
		time.Sleep(2 * time.Second)
		if n := sock.count("WATCHDOG=1", quiet); n != 0 {
			t.Fatalf("%d heartbeats after the scans stopped being live, want none", n)
		}
	})

	// The hung scan's page has left before systemd can kill the process,
	// whatever the heartbeat's phase: before half of WatchdogSec and the
	// second it takes at least to see the hang, counted from its start, and
	// so before WatchdogSec has passed since the last heartbeat (#2098).
	// The mutant scan_hung_ignores_watchdog turns it red.
	t.Run("a hung scan is paged before the kill", func(t *testing.T) {
		t.Parallel()
		sock := newNotifySocket(t)
		_, addr, _ := start(t, sock, minWatchdog)
		beat := sock.wait(t, "READY=1", 30*time.Second) // systemd's clock starts here
		hung := hang(t, addr)
		earliest := hung.Add(time.Second + minWatchdog/2)
		var paged time.Time
		for paged.IsZero() && time.Now().Before(hung.Add(20*time.Second)) {
			time.Sleep(50 * time.Millisecond)
			res, err := (&http.Client{Timeout: 2 * time.Second}).Get("http://" + addr + "/api/alarms/journal?kind=notify")
			if err != nil {
				t.Fatalf("the journal during the hang: %v", err)
			}
			var j struct {
				Events []alarm.Event `json:"events"`
			}
			err = json.NewDecoder(res.Body).Decode(&j)
			res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range j.Events {
				if e.ID == ScanHungAlarmID && e.Kind == alarm.KindNotify && e.Result == alarm.NotifySent {
					paged = e.Time()
				}
			}
		}
		for _, m := range sock.all() {
			if strings.Contains(m.text, "WATCHDOG=1") {
				beat = m.at
			}
		}
		t.Logf("paged %v into the hang; killed from %v at the earliest, here at %v",
			paged.Sub(hung).Round(time.Millisecond), earliest.Sub(hung), beat.Add(minWatchdog).Sub(hung).Round(time.Millisecond))
		if paged.IsZero() || !paged.Before(earliest) || !paged.Before(beat.Add(minWatchdog)) {
			t.Fatal("the page came too late, or not at all")
		}
	})
}
