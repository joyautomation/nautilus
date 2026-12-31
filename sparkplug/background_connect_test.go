package sparkplug

import (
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
