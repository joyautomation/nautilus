package iobind

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/iolist"
)

const checked = `
modules:
  - id: RIO
    driver: modbus
    endpoint: 192.168.20.20
    unit-id: 3
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
      DO: { channels: 2, table: coil }
  - { id: P101, driver: modbus, endpoint: 192.168.20.11, unit-id: 1 }
signals:
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 100] }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0 }
  - { signal: WetWell.Door, at: RIO.DI1 }
  - { signal: WetWell.Lamp, at: RIO.DI2, monitor: true }
  - { signal: WetWell.Spare3, at: RIO.DI3, allow: { IO010: "wired for the next phase" } }
  - { signal: WetWell.Horn, at: RIO.DO0, fail: "off" }
  - { signal: WetWell.Beacon, at: RIO.DO1, fail: "on", allow: { IO020: "rack comm-loss config, sheet 4" } }
  - { signal: P101.Running, kind: DI, at: P101, table: holding, address: 2000, format: "bit:0", fail: false }
  - { signal: P101.Amps, kind: AI, at: P101, table: holding, address: 2002, format: int16, scale: 0.1, unverified: true }
  - { at: RIO.DI7, spare: true }
`

func checks(t *testing.T, bind bool, refs []string, disabled map[string]bool) (errs, warns []string) {
	t.Helper()
	set, probs := resolve(t, checked, env(bind))
	if probs != "" {
		t.Fatal(probs)
	}
	read := map[string]bool{}
	for _, r := range refs {
		read[r] = true
	}
	e, w := set.Checks(func(tag string) bool { return read[tag] }, disabled)
	for _, p := range e {
		errs = append(errs, p.Error())
	}
	for _, p := range w {
		warns = append(warns, p.Error())
	}
	return errs, warns
}

func ids(ps []string) string {
	var out []string
	for _, p := range ps {
		// io.yaml:<line>: <ID>: ...
		parts := strings.SplitN(p, ": ", 3)
		out = append(out, parts[0]+" "+parts[1])
	}
	return strings.Join(out, ", ")
}

// IO010 is a wired input nothing reads; monitor: and allow: keep it quiet,
// a networked device's input is telemetry and never counts, and a spare is
// no signal. IO012 is each unverified row. IO020 is every fail: no driver
// enforces, Modbus included, unless the row says where it is enforced.
func TestChecksWarnings(t *testing.T) {
	refs := []string{"LIT101_Level", "LSHH101", "WetWell_Horn", "WetWell_Beacon"}
	for _, bind := range []bool{true, false} {
		errs, warns := checks(t, bind, refs, nil)
		if len(errs) != 0 {
			t.Errorf("bind %v: errors %v", bind, errs)
		}
		want := "io.yaml:15 IO010, io.yaml:18 IO020, io.yaml:20 IO020, io.yaml:21 IO012"
		if got := ids(warns); got != want {
			t.Errorf("bind %v: warnings\n %s\nwant\n %s\n%s", bind, got, want, strings.Join(warns, "\n"))
		}
	}
	_, warns := checks(t, true, refs, nil)
	if !strings.Contains(warns[1], "fail: off is recorded, not enforced by modbus") {
		t.Errorf("IO020 with bindings on names the driver: %s", warns[1])
	}
	_, warns = checks(t, false, refs, nil)
	if !strings.Contains(warns[1], "not enforced here (bindings off") {
		t.Errorf("IO020 with bindings off says so: %s", warns[1])
	}
	// A referenced input is quiet.
	if _, warns := checks(t, true, append(refs, "WetWell_Door"), nil); strings.Contains(ids(warns), "IO010") {
		t.Errorf("a referenced input warned: %v", warns)
	}
}

// check.disable switches IO010 and IO012 off project-wide, never IO020.
func TestChecksDisabled(t *testing.T) {
	_, warns := checks(t, true, []string{"LIT101_Level", "LSHH101"}, map[string]bool{"IO010": true, "IO012": true, "IO020": true})
	if got := ids(warns); got != "io.yaml:18 IO020, io.yaml:20 IO020" {
		t.Errorf("warnings: %s", got)
	}
}

// tenth is 0.1 at run time, so tenth+0.2 is 0.30000000000000004, not
// the constant 0.3 the compiler would fold it to.
var tenth = 0.1

// The fail table (§5): a driver not in it records; the PLCnext watchdog
// enforces off on a DO and the raw zero on an AO, and contradicts the rest.
func TestFailVerdict(t *testing.T) {
	for _, c := range []struct {
		c    FailCase
		want Verdict
	}{
		{FailCase{Driver: "modbus", Kind: iolist.DO, Fail: "off"}, Recorded},
		{FailCase{Driver: "", Kind: iolist.DO, Fail: "on"}, Recorded},
		{FailCase{Driver: "plcnext", Kind: iolist.DO, Fail: "off"}, Enforced},
		{FailCase{Driver: "PLCnext", Kind: iolist.DO, Fail: "on"}, Contradicted},
		{FailCase{Driver: "plcnext", Kind: iolist.DO, Fail: "hold"}, Contradicted},
		{FailCase{Driver: "plcnext", Kind: iolist.AO, Fail: 0}, Enforced},
		{FailCase{Driver: "plcnext", Kind: iolist.AO, Fail: 4.0, RawZero: 4}, Enforced},
		{FailCase{Driver: "plcnext", Kind: iolist.AO, Fail: 0, RawZero: 4}, Contradicted},
		{FailCase{Driver: "plcnext", Kind: iolist.AO, Fail: tenth + 0.2, RawZero: 0.3}, Enforced},
		{FailCase{Driver: "plcnext", Kind: iolist.AO, Fail: 4.001, RawZero: 4}, Contradicted},
		{FailCase{Driver: "plcnext", Kind: iolist.AO, Fail: 12.5}, Contradicted},
		{FailCase{Driver: "plcnext", Kind: iolist.AO, Fail: "hold"}, Contradicted},
		{FailCase{Driver: "plcnext", Kind: iolist.DI, Fail: false}, Recorded},
	} {
		got, why := FailVerdict(c.c)
		if got != c.want {
			t.Errorf("%+v: %v, want %v", c.c, got, c.want)
		}
		if (got == Contradicted) != (why != "") {
			t.Errorf("%+v: a contradiction says why, nothing else does: %q", c.c, why)
		}
	}
}

// IO021 is an error, and allow: does not silence it.
func TestChecksContradictionIsAnError(t *testing.T) {
	saved := failRules["modbus"]
	t.Cleanup(func() {
		if saved == nil {
			delete(failRules, "modbus")
		} else {
			failRules["modbus"] = saved
		}
	})
	// Stand Modbus in for a driver that contradicts, until a list binds one.
	failRules["modbus"] = failRules["plcnext"]
	errs, warns := checks(t, true, []string{"LIT101_Level", "LSHH101", "WetWell_Door"}, nil)
	if got := ids(errs); got != "io.yaml:19 IO021" {
		t.Errorf("errors: %s", got)
	}
	if strings.Contains(ids(warns), "IO021") || strings.Contains(ids(warns), "io.yaml:18 ") {
		t.Errorf("warnings: %s (the enforced off is not IO020)", ids(warns))
	}
}

// An AO's raw zero comes from either scaling form: range: [4, 20] over a
// raw [0, 10000] puts raw 0 at 4, so on a driver that zeroes its outputs
// fail: 0 is contradicted and fail: 4 is enforced.
func TestFailCaseRawZeroFromTheRange(t *testing.T) {
	list := `
modules:
  - id: RIO
    driver: modbus
    endpoint: 192.0.2.1
    groups:
      AO: { channels: 4, table: holding, format: int16, raw: [0, 10000] }
signals:
  - { signal: WetWell.Valve, at: RIO.AO0, range: [4, 20], fail: 0 }
  - { signal: WetWell.Gate, at: RIO.AO1, range: [4, 20], fail: 4 }
  - { signal: WetWell.Pump, at: RIO.AO2, scale: 0.01, offset: 2, fail: 2 }
  - { signal: WetWell.Fan, at: RIO.AO3, scale: 0.01, fail: 0 }
`
	set, probs := resolve(t, list, env(true))
	if probs != "" {
		t.Fatal(probs)
	}
	for i, want := range []float64{4, 4, 2, 0} {
		if c := set.FailCase(i); c.RawZero != want || c.Driver != "modbus" || c.Kind != iolist.AO {
			t.Errorf("row %d: %+v, raw zero want %g", i, c, want)
		}
	}
	saved := failRules["modbus"]
	t.Cleanup(func() {
		if saved == nil {
			delete(failRules, "modbus")
		} else {
			failRules["modbus"] = saved
		}
	})
	failRules["modbus"] = failRules["plcnext"]
	errs, _ := set.Checks(func(string) bool { return true }, nil)
	if len(errs) != 1 || errs[0].ID != "IO021" || !strings.Contains(errs[0].Msg, "WetWell.Valve") || !strings.Contains(errs[0].Msg, "raw zero (4 here)") {
		t.Errorf("want one IO021, on WetWell.Valve: %v", errs)
	}
}
