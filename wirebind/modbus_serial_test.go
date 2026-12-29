//go:build !js

package wirebind

import (
	"strings"
	"testing"
)

func TestModbusSerialSource(t *testing.T) {
	src, err := ModbusSource("A", map[string]any{"serial": "/dev/ttyUSB0", "baud": 9600, "parity": "none", "stop-bits": 2, "unit-id": 3})
	if err != nil || src.Serial != "/dev/ttyUSB0" || src.Baud != 9600 || src.Parity != "none" || src.StopBits != 2 || src.Host != "" {
		t.Fatalf("%+v, %v", src, err)
	}
	if got := Endpoint(src); got != "serial /dev/ttyUSB0 unit 3" {
		t.Errorf("endpoint %q", got)
	}
	for _, c := range []struct {
		keys map[string]any
		want string
	}{
		{map[string]any{"serial": "/dev/x", "endpoint": "h", "unit-id": 1}, "two ways to reach one device"},
		{map[string]any{}, "or serial:"},
		{map[string]any{"endpoint": "h", "baud": 9600}, "goes with serial:"},
		{map[string]any{"serial": "/dev/x"}, "unit-id: 1..247"},
		{map[string]any{"serial": "/dev/x", "unit-id": 1, "parity": "mark"}, "even, odd or none"},
		{map[string]any{"serial": "/dev/x", "unit-id": 1, "stop-bits": 3}, "not 1 or 2"},
		{map[string]any{"serial": "/dev/x", "unit-id": 1, "baud": "fast"}, "not a baud rate"},
	} {
		if _, err := ModbusSource("A", c.keys); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: got %v, want %q", c.keys, err, c.want)
		}
	}
}
