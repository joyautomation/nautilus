package main

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	mqttsrv "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"

	"github.com/joyautomation/nautilus/internal/testmqtt"
)

// frontedBroker is a broker behind a port that is broken until up: it
// drops every connection, or (silent) takes it and answers nothing.
type frontedBroker struct {
	ln     net.Listener
	target string
	silent bool

	mu   sync.Mutex
	open bool
	held []net.Conn
	met  int // connections taken while broken
}

func newFrontedBroker(t *testing.T, silent bool) *frontedBroker {
	t.Helper()
	srv := mqttsrv.New(&mqttsrv.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err := srv.AddHook(new(auth.AllowHook), nil); err != nil {
		t.Fatal(err)
	}
	tcp := testmqtt.NewTCP(srv, listeners.Config{ID: "t", Address: "127.0.0.1:0"})
	if err := srv.AddListener(tcp); err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = testmqtt.Close(srv) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &frontedBroker{ln: ln, target: tcp.Address(), silent: silent}
	t.Cleanup(func() {
		ln.Close()
		b.up() // drops what is held
	})
	go b.serve()
	return b
}

func (b *frontedBroker) serve() {
	for {
		c, err := b.ln.Accept()
		if err != nil {
			return
		}
		b.mu.Lock()
		if !b.open {
			b.met++
		}
		switch {
		case b.open:
			go forward(c, b.target)
		case b.silent:
			b.held = append(b.held, c)
		default:
			c.Close()
		}
		b.mu.Unlock()
	}
}

// tried waits for a connect attempt to have met the broken broker.
func (b *frontedBroker) tried(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		b.mu.Lock()
		met := b.met
		b.mu.Unlock()
		if met > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the node never tried the broker")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (b *frontedBroker) up() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.open = true
	for _, c := range b.held {
		c.Close()
	}
	b.held = nil
}

func forward(down net.Conn, target string) {
	up, err := net.Dial("tcp", target)
	if err != nil {
		down.Close()
		return
	}
	go func() { _, _ = io.Copy(up, down); up.Close() }()
	_, _ = io.Copy(down, up)
	down.Close()
}

// naut run serves its tag API without waiting for the broker, and the edge
// node is born once a broker that was away, or silent, at start is back
// (cuttle ask 33). It says "sparkplug up" only then.
func TestNautRunSparkplugBrokerNotThereAtStart(t *testing.T) {
	if testing.Short() {
		t.Skip("builds naut")
	}
	bin := buildNautCLI(t, t.TempDir(), nil)
	for name, silent := range map[string]bool{"away": false, "silent": true} {
		t.Run(name, func(t *testing.T) {
			broker := newFrontedBroker(t, silent)
			born := make(chan struct{}, 8)
			watch := mqtt.NewClient(mqtt.NewClientOptions().AddBroker("tcp://" + broker.target).SetClientID("watch"))
			if tok := watch.Connect(); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
				t.Fatal(tok.Error())
			}
			t.Cleanup(func() { watch.Disconnect(50) })
			tok := watch.Subscribe("spBv1.0/Plant/NBIRTH/Edge1", 1, func(mqtt.Client, mqtt.Message) { born <- struct{}{} })
			if !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
				t.Fatal(tok.Error())
			}

			dir := t.TempDir()
			for file, body := range map[string]string{
				"nautilus.yaml": "name: late\ntasks:\n  - program: main.st\n    scan: 50ms\ntags:\n  - { name: X, role: state, init: 1 }\n" +
					"server:\n  addr: \"127.0.0.1:0\"\nsparkplug:\n  broker: tcp://" + broker.ln.Addr().String() + "\n  group-id: Plant\n  edge-node: Edge1\n",
				"main.st": "PROGRAM Main\nVAR_EXTERNAL\n  X : DINT;\nEND_VAR\n  X := X + 1;\nEND_PROGRAM\n",
			} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(bin, "run")
			cmd.Dir = dir
			for _, kv := range os.Environ() {
				if !strings.HasPrefix(kv, "NAUTILUS_ADDR=") {
					cmd.Env = append(cmd.Env, kv)
				}
			}
			var stdout, stderr lockedBuffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			start := time.Now()
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan struct{})
			go func() { cmd.Wait(); close(exited) }()
			t.Cleanup(func() {
				cmd.Process.Kill()
				<-exited
			})
			api := apiAddrFromBanner(t, stdout.String, exited, stderr.String)
			resp, err := http.Get("http://" + api + "/api/drivers")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			// The broker's connect timeout is 30 s: a start that waits
			// for it takes longer than this.
			if d := time.Since(start); d > 20*time.Second {
				t.Errorf("the tag API answered after %v", d)
			}
			if out := stdout.String() + stderr.String(); strings.Contains(out, "sparkplug up") {
				t.Errorf("said sparkplug up with no broker:\n%s", out)
			}
			broker.tried(t)
			broker.up()
			select {
			case <-born:
			case <-time.After(60 * time.Second):
				t.Fatalf("never born; stderr:\n%s", stderr.String())
			}
			deadline := time.Now().Add(10 * time.Second)
			for !strings.Contains(stderr.String(), "sparkplug up") {
				if time.Now().After(deadline) {
					t.Fatalf("born but not said; stderr:\n%s", stderr.String())
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}
