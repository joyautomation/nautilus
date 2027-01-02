package project

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/runtime"
	"gopkg.in/yaml.v3"
)

// connectKeepalive accepts one MQTT connection and returns the keepalive,
// in seconds, that its CONNECT packet asks the broker for.
func connectKeepalive(l net.Listener) (uint16, error) {
	c, err := l.Accept()
	l.Close() // one CONNECT is all this reads: a retry is turned away at once
	if err != nil {
		return 0, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(c)
	if _, err := r.ReadByte(); err != nil { // packet type
		return 0, err
	}
	if _, err := binary.ReadUvarint(r); err != nil { // remaining length
		return 0, err
	}
	// "MQTT" with its length, the level and the flags, then the keepalive.
	head := make([]byte, 10)
	if _, err := io.ReadFull(r, head); err != nil {
		return 0, err
	}
	// CONNACK "not authorized": the keepalive is read, so the node's attempt
	// can end at once.
	_, err = c.Write([]byte{0x20, 0x02, 0x00, 0x05})
	return binary.BigEndian.Uint16(head[8:]), err
}

// sparkplug.keepalive reaches the broker in the node's CONNECT; absent, it is
// 30 s.
func TestSparkplugKeepaliveReachesTheBroker(t *testing.T) {
	for key, want := range map[string]uint16{"": 30, "  keepalive: 1s\n": 1, "  keepalive: 10s\n": 10, "  keepalive: 65535s\n": 65535} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		p, err := Load(fsys(manifest+"\nsparkplug:\n  broker: tcp://"+l.Addr().String()+"\n  group-id: Joy\n"+key), "")
		if err != nil {
			t.Fatalf("%q: %v", key, err)
		}
		rt, err := runtime.New(p.Runtime)
		if err != nil {
			t.Fatal(err)
		}
		n, err := p.Sparkplug(rt)
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan uint16, 1)
		go func() {
			k, err := connectKeepalive(l)
			if err != nil {
				t.Errorf("%q: %v", key, err)
			}
			got <- k
		}()
		ctx, cancel := context.WithCancel(context.Background())
		_ = n.Start(ctx) // refused, by the CONNACK above
		select {
		case k := <-got:
			if k != want {
				t.Errorf("%q: CONNECT keepalive %d s, want %d", key, k, want)
			}
		case <-time.After(15 * time.Second):
			t.Errorf("%q: the node did not connect", key)
		}
		cancel()
		n.Stop()
	}
}

var badKeepalives = []string{"0s", "-5s", "999ms", "65536s"}

func TestSparkplugKeepaliveRefused(t *testing.T) {
	for _, v := range badKeepalives {
		_, err := Load(fsys(manifest+"\nsparkplug:\n  broker: tcp://x:1883\n  group-id: Joy\n  keepalive: "+v+"\n"), "")
		if err == nil || !strings.Contains(err.Error(), "sparkplug.keepalive") || !strings.Contains(err.Error(), "1s to 65535s") {
			t.Errorf("%s: Load = %v, want the keepalive refused with its range", v, err)
		}
	}
}

// The host's key takes the same range, and what it takes reaches its config.
func TestSparkplugHostKeepalive(t *testing.T) {
	load := func(key string) error {
		_, err := Load(hostDriverFiles("tcp://192.0.2.1:1883", key), "")
		return err
	}
	for _, v := range badKeepalives {
		err := load("  keepalive: " + v + "\n")
		if err == nil || !strings.Contains(err.Error(), "sparkplug-host: keepalive") || !strings.Contains(err.Error(), "1s to 65535s") {
			t.Errorf("%s: Load = %v, want the keepalive refused with its range", v, err)
		}
	}
	for key, want := range map[string]time.Duration{"": 0, "keepalive: 1s": time.Second, "keepalive: 65535s": 65535 * time.Second} {
		if key != "" {
			if err := load("  " + key + "\n"); err != nil {
				t.Errorf("%s: %v", key, err)
			}
		}
		var d DriverConfig
		if err := yaml.Unmarshal([]byte(key), &d); err != nil {
			t.Fatal(err)
		}
		if got := hostConfig(d).Keepalive; got != want {
			t.Errorf("%q: Keepalive = %v, want %v", key, got, want)
		}
	}
}

// Sim-only builds no host driver, and still refuses the key.
func TestSparkplugHostKeepaliveRefusedInSimOnly(t *testing.T) {
	files := map[string]string{}
	for name, f := range hostDriverFiles("tcp://192.0.2.1:1883", "  keepalive: 500ms\n") {
		files[name] = string(f.Data)
	}
	_, err := simLoad(t, files)
	if err == nil || !strings.Contains(err.Error(), "sparkplug-host: keepalive") {
		t.Errorf("Load = %v, want the keepalive refused", err)
	}
}

// So it does a command-max-age out of range.
func TestSparkplugHostCommandMaxAgeRefusedInSimOnly(t *testing.T) {
	files := map[string]string{}
	for name, f := range hostDriverFiles("tcp://192.0.2.1:1883", "  command-max-age: 999ms\n") {
		files[name] = string(f.Data)
	}
	_, err := simLoad(t, files)
	if err == nil || !strings.Contains(err.Error(), "sparkplug-host: command-max-age") {
		t.Errorf("Load = %v, want command-max-age refused", err)
	}
}
