package sparkplug

import "testing"

func TestShownBrokerURL(t *testing.T) {
	for in, want := range map[string]string{
		"tcp://localhost:1883":         "tcp://localhost:1883",
		"tcp://edge:hunter2@host:1883": "tcp://host:1883",
		"ssl://edge@host:8883":         "ssl://host:8883",
		"ws://u:p%40s@host:80/mqtt":    "ws://host:80/mqtt",
		"tcp://u:p@ss/w?rd#@host:1883": "tcp://host:1883",
		"u:p@host:1883":                "host:1883",
		"":                             "",
	} {
		if got := ShownBrokerURL(in); got != want {
			t.Errorf("ShownBrokerURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// Status is served over HTTP, so it must not carry the broker login.
func TestNodeStatusHidesBrokerLogin(t *testing.T) {
	n := &Node{cfg: Config{BrokerURL: "tcp://edge:hunter2@host:1883"}}
	if got := n.Status().Broker; got != "tcp://host:1883" {
		t.Errorf("Status().Broker = %q", got)
	}
}
