package fbdmap

import "testing"

// Every instruction has a backing type, and each IEC name writes back as
// one instruction whose entry reads it the same way.
func TestTableIsWholeBothWays(t *testing.T) {
	for k, d := range Instrs {
		if Backing[k] == "" {
			t.Errorf("%s: no backing type", k)
		}
		logix, w, ok := ForIEC(d.Fn)
		if !ok {
			t.Errorf("%s (%s): not written back", k, d.Fn)
			continue
		}
		if w.Fn != d.Fn || Backing[logix] != Backing[k] {
			t.Errorf("%s writes back as %s (%s, %s), want the same function and backing type", k, logix, w.Fn, Backing[logix])
		}
		for logixPin, iec := range d.Pins {
			if got := d.LogixPin(iec); got != logixPin {
				t.Errorf("%s: IEC pin %s writes as %q, want %q", k, iec, got, logixPin)
			}
		}
	}
	for iec, want := range map[string]string{"GT": "GT", "EQ": "EQ", "TON": "TONR", "R_TRIG": "OSRI", "SR": "SETD", "RS": "RESD", "AND": "BAND", "NOT": "BNOT"} {
		if got, _, _ := ForIEC(iec); got != want {
			t.Errorf("ForIEC(%s) = %q, want Studio v38's %q", iec, got, want)
		}
	}
	if _, _, ok := ForIEC("PID"); ok {
		t.Errorf("PID has no Logix FBD form in the table")
	}
}
