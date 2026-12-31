package sparkplug

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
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
