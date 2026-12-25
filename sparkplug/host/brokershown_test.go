package host

import "testing"

// Status is served over HTTP, so it must not carry the broker login.
func TestStatusHidesBrokerLogin(t *testing.T) {
	d := &Driver{cfg: Config{BrokerURL: "tcp://edge:hunter2@host:1883"}}
	if got := d.Status().Broker; got != "tcp://host:1883" {
		t.Errorf("Status().Broker = %q", got)
	}
}
