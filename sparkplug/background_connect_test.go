package sparkplug

import (
	"bytes"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/sparkplug/internal/linkcut"
)

// startBackground starts a node on a proxy that fault has already broken,
// and checks Start came back without the broker.
func startBackground(t *testing.T, addr string) *Node {
	t.Helper()
	n := newRedundantNode(t, "tcp://"+addr, WithBackgroundConnect())
	n.retryInterval = 100 * time.Millisecond
	n.connectTimeout = 500 * time.Millisecond
	started := make(chan error, 1)
	go func() { started <- n.Start(t.Context()) }()
	select {
	case err := <-started:
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
	case <-time.After(400 * time.Millisecond): // under one attempt's timeout
		t.Fatal("Start waited for the broker")
	}
	return n
}

// A broker that is away, or that answers nothing, when the node starts does
// not hold Start, and the node is born once it is back.
func TestBackgroundConnectBirthsWhenTheBrokerComes(t *testing.T) {
	for name, fault := range map[string]func(*linkcut.Proxy){
		"away":   (*linkcut.Proxy).Cut,
		"silent": (*linkcut.Proxy).Hang,
	} {
		t.Run(name, func(t *testing.T) {
			broker := testBroker(t)
			w := watchWire(t, "tcp://"+broker)
			proxy := linkcut.New(t, broker)
			fault(proxy)
			n := startBackground(t, proxy.Addr())
			defer n.Stop()
			time.Sleep(700 * time.Millisecond) // past a silent attempt's timeout
			if k := w.kinds(); len(k) != 0 || n.Status().Connected {
				t.Fatalf("sent %v, connected %v with no broker", k, n.Status().Connected)
			}
			proxy.Restore()
			w.waitCount(t, "NBIRTH", 1)
		})
	}
}

// Stop returns while the first connect is still being retried, or is held
// by a silent broker, and the node starts again after it.
func TestBackgroundConnectStops(t *testing.T) {
	for name, fault := range map[string]func(*linkcut.Proxy){
		"away":   (*linkcut.Proxy).Cut,
		"silent": (*linkcut.Proxy).Hang,
	} {
		t.Run(name, func(t *testing.T) {
			broker := testBroker(t)
			w := watchWire(t, "tcp://"+broker)
			proxy := linkcut.New(t, broker)
			fault(proxy)
			n := startBackground(t, proxy.Addr())
			time.Sleep(50 * time.Millisecond)
			done := make(chan struct{})
			go func() { n.Stop(); close(done) }()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("Stop did not return")
			}
			proxy.Restore()
			time.Sleep(800 * time.Millisecond)
			if k := w.kinds(); len(k) != 0 {
				t.Fatalf("a stopped node sent %v", k)
			}
			if err := n.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			defer n.Stop()
			w.waitCount(t, "NBIRTH", 1)
		})
	}
}

// A broker URL that does not parse fails the Start: there is nothing to
// retry, and nothing would ever say so.
func TestBackgroundConnectRefusesABadURL(t *testing.T) {
	n := newRedundantNode(t, "tcp://host name:1883", WithBackgroundConnect())
	if err := n.Start(t.Context()); err == nil || !strings.Contains(err.Error(), "not a broker URL") {
		t.Fatalf("Start: %v", err)
	}
	n.Stop()
}

// A new reason is a new line: a broker that was away and comes back refusing
// the login must say so.
func TestBackgroundConnectLogsANewReason(t *testing.T) {
	var refuse atomic.Bool
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if refuse.Load() {
				_, _ = c.Read(make([]byte, 1024))
				_, _ = c.Write([]byte{0x20, 2, 0, 5}) // CONNACK: not authorized
			}
			_ = c.Close()
		}
	}()
	var out syncBuffer
	n, err := New(newRuntimeForGate(t), Config{BrokerURL: "tcp://" + ln.Addr().String(), GroupID: "Plant", EdgeNode: "Edge1",
		Log: slog.New(slog.NewTextHandler(&out, nil))}, WithBackgroundConnect())
	if err != nil {
		t.Fatal(err)
	}
	n.retryInterval = 20 * time.Millisecond
	if err := n.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	time.Sleep(200 * time.Millisecond)
	refuse.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(strings.ToLower(out.String()), "not authorized") {
		if time.Now().After(deadline) {
			t.Fatalf("the refusal was never logged:\n%s", out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The retries are silent but for one line: the first failure, with why.
func TestBackgroundConnectLogsOneFailure(t *testing.T) {
	var out syncBuffer
	n, err := New(newRuntimeForGate(t), Config{BrokerURL: "tcp://127.0.0.1:1", GroupID: "Plant", EdgeNode: "Edge1",
		Log: slog.New(slog.NewTextHandler(&out, nil))}, WithBackgroundConnect())
	if err != nil {
		t.Fatal(err)
	}
	n.retryInterval = 20 * time.Millisecond
	if err := n.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // many retries
	n.Stop()
	if got := strings.Count(out.String(), "cannot connect to the broker"); got != 1 {
		t.Errorf("%d failure lines, want 1:\n%s", got, out.String())
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// A connection the broker resets fails with a message naming the port that
// attempt used: still one reason, one line.
func TestBackgroundConnectLogsAResetOnce(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var resets atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Read(make([]byte, 1024))
			_ = c.(*net.TCPConn).SetLinger(0) // close with a RST
			_ = c.Close()
			resets.Add(1)
		}
	}()
	var out syncBuffer
	n, err := New(newRuntimeForGate(t), Config{BrokerURL: "tcp://" + ln.Addr().String(), GroupID: "Plant", EdgeNode: "Edge1",
		Log: slog.New(slog.NewTextHandler(&out, nil))}, WithBackgroundConnect())
	if err != nil {
		t.Fatal(err)
	}
	n.retryInterval = 20 * time.Millisecond
	if err := n.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for resets.Load() < 6 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	n.Stop()
	got := out.String()
	if !strings.Contains(got, "->127.0.0.1:") {
		t.Fatalf("no error naming a port, so this proves nothing:\n%s", got)
	}
	if c := strings.Count(got, "cannot connect to the broker"); c != 1 {
		t.Errorf("%d failure lines, want 1:\n%s", c, got)
	}
}
