package runtime

import (
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// A whole delivery under the instance's name that cannot be taken for its
// shape leaves each member it covers on a value that is no longer the
// device's: those members read Bad, not Good, until a whole delivery is
// taken (naut-lead's ruling, 11-29). A member that came under its own path
// in the same delivery is the device's and stays Good; memory and commands
// are no readings and stay Good.
func TestARefusedWholeDeliveryMakesItsMembersBad(t *testing.T) {
	r, d := newPumpRuntime(t, "")
	d.set("P101", pumpValue(t, r))
	r.Scan()
	if q := r.Quality(); len(q) != 0 {
		t.Fatalf("setup: a healthy instance reports %v", q)
	}

	d.set("P101", ir.IntVal(7)) // not a Pump
	r.Scan()
	covered := []string{"P101.Running", "P101.Speed", "P101.Fault", "P101.Status.Code"}
	for _, m := range covered {
		if q := r.TagQuality(m); q != nio.Bad {
			t.Errorf("refused: TagQuality(%s) = %v, want Bad", m, q)
		}
		if q := r.Quality()[m]; q != nio.Bad {
			t.Errorf("refused: Quality()[%s] = %v, want Bad", m, q)
		}
		if q := r.InstanceMemberQualities()["P101"][m]; q != nio.Bad {
			t.Errorf("refused: InstanceMemberQualities %s = %v, want Bad", m, q)
		}
	}
	for _, m := range []string{"P101.RunHours", "P101.Cmd.Start"} {
		if q := r.TagQuality(m); q != nio.Good {
			t.Errorf("refused: %s (no reading) = %v, want Good", m, q)
		}
	}

	// A delivery that carries no whole value does not clear it.
	d.mu.Lock()
	delete(d.in, "P101")
	d.mu.Unlock()
	r.Scan()
	if q := r.TagQuality("P101.Speed"); q != nio.Bad {
		t.Errorf("no whole delivery since: P101.Speed = %v, want still Bad", q)
	}

	// Refused again, but Speed comes under its own path in the same
	// delivery: Speed is the device's, the rest are not.
	d.set("P101", ir.IntVal(8))
	d.set("P101.Speed", 31.0)
	r.Scan()
	if q := r.TagQuality("P101.Speed"); q != nio.Good {
		t.Errorf("delivered under its own path: P101.Speed = %v, want Good", q)
	}
	if q := r.TagQuality("P101.Running"); q != nio.Bad {
		t.Errorf("covered by the refused delivery: P101.Running = %v, want Bad", q)
	}

	// The next whole delivery that is taken: every member Good again.
	d.mu.Lock()
	delete(d.in, "P101.Speed")
	d.mu.Unlock()
	d.set("P101", pumpValue(t, r))
	r.Scan()
	for _, m := range covered {
		if q := r.TagQuality(m); q != nio.Good {
			t.Errorf("taken again: %s = %v, want Good", m, q)
		}
	}
	if got := r.InstanceMemberQualities(); got != nil {
		t.Errorf("taken again: InstanceMemberQualities = %v, want nil", got)
	}
}

// A fill of an extended type: a base value with the wrong member names is
// refused and its members read Bad; the next base value that is taken
// clears them.
func TestARefusedFillOfAnExtendedTypeMakesItsMembersBad(t *testing.T) {
	d := &instDriver{in: nio.Values{"M1": logixMotor([2]string{"Speed", "Running"}, 42, true)}}
	r := newFillRuntime(t, d, "Motor", extendDef())
	r.Scan()
	if q := r.TagQuality("M1.Speed"); q != nio.Good {
		t.Fatalf("setup: M1.Speed = %v", q)
	}
	d.set("M1", logixMotor([2]string{"Spd", "Running"}, 43, false))
	r.Scan()
	for _, m := range []string{"M1.Speed", "M1.Running"} {
		if q := r.TagQuality(m); q != nio.Bad {
			t.Errorf("refused fill: %s = %v, want Bad", m, q)
		}
	}
	if q := r.TagQuality("M1.Hours"); q != nio.Good {
		t.Errorf("refused fill: M1.Hours (memory) = %v, want Good", q)
	}
	d.set("M1", logixMotor([2]string{"Speed", "Running"}, 44, true))
	r.Scan()
	for _, m := range []string{"M1.Speed", "M1.Running"} {
		if q := r.TagQuality(m); q != nio.Good {
			t.Errorf("fill taken again: %s = %v, want Good", m, q)
		}
	}
}

// The base fill taken clears what the refused one marked, the extension's
// own reading included, even when that reading is not in the delivery that
// clears it.
func TestATakenFillClearsTheExtensionToo(t *testing.T) {
	def := InstanceDef{Members: map[string]MemberDef{"Speed": {Kind: MemberFrom}, "Running": {Kind: MemberFrom}, "Hours": {Kind: MemberFrom}}}
	d := &instDriver{in: nio.Values{"M1": logixMotor([2]string{"Speed", "Running"}, 42, true), "M1.Hours": 3.0}}
	r := newFillRuntime(t, d, "Motor", def)
	r.Scan()
	d.mu.Lock()
	d.in["M1"] = logixMotor([2]string{"Spd", "Running"}, 43, false)
	delete(d.in, "M1.Hours")
	d.mu.Unlock()
	r.Scan()
	if q := r.TagQuality("M1.Hours"); q != nio.Bad {
		t.Fatalf("refused fill, Hours not in it: M1.Hours = %v, want Bad", q)
	}
	d.set("M1", logixMotor([2]string{"Speed", "Running"}, 44, true))
	r.Scan()
	if q := r.TagQuality("M1.Hours"); q != nio.Good {
		t.Errorf("fill taken again: M1.Hours = %v, want Good", q)
	}
}

// After a refused whole value, a member the device then delivers under its
// own path (no whole value in that delivery) is the device's fresh reading:
// Good, while its siblings stay Bad (naut-lead's #1535 review).
func TestAnOwnPathDeliveryAfterARefusalIsGood(t *testing.T) {
	r, d := newPumpRuntime(t, "")
	d.set("P101", pumpValue(t, r))
	r.Scan()
	d.set("P101", ir.IntVal(7))
	r.Scan()
	if q := r.TagQuality("P101.Speed"); q != nio.Bad {
		t.Fatalf("setup: refused, P101.Speed = %v", q)
	}
	d.mu.Lock()
	delete(d.in, "P101")
	d.in["P101.Speed"] = 33.0
	d.mu.Unlock()
	r.Scan()
	if q := r.TagQuality("P101.Speed"); q != nio.Good {
		t.Errorf("delivered under its own path since: P101.Speed = %v, want Good", q)
	}
	for _, m := range []string{"P101.Running", "P101.Fault", "P101.Status.Code"} {
		if q := r.TagQuality(m); q != nio.Bad {
			t.Errorf("not delivered since the refusal: %s = %v, want Bad", m, q)
		}
	}
}
