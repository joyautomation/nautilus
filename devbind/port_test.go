package devbind

import (
	"os"
	"strings"
	"testing"
	"testing/fstest"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/iolink"
	"github.com/joyautomation/nautilus/lang/ir"
)

const levelFile = "acme-level100-20261118-IODD1.1.xml"

// Level100's identity (vendor 65261, device 1048577), its process data in
// (FE 0D FF D1: Level -12.5, Temperature -3, Ready, SP1 set) and its
// process data out (Teach bit 0, Mode bits 3..1, Lock bit 7).
const (
	levelVendor, levelDevice = 65261, 1048577
	levelImage               = "fe0dffd1"
)

func portFS(t *testing.T, profile string) fstest.MapFS {
	t.Helper()
	fsys := vendored(t, profile)
	raw, err := os.ReadFile("../iolink/iodd/testdata/" + levelFile)
	if err != nil {
		t.Fatal(err)
	}
	fsys["iodd/"+levelFile] = &fstest.MapFile{Data: raw}
	return fsys
}

func pfMaster(t *testing.T, mod func(*Device)) *Set {
	t.Helper()
	d := Device{Name: "M", Profile: "pepperl-fuchs-ice3", Endpoint: "h",
		Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}}}
	if mod != nil {
		mod(&d)
	}
	s, err := Resolve(portFS(t, d.Profile), []Device{d})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A port device is a struct tag of its own, derived from its IODD, with
// the two companion tags and a command tag per process data out item; the
// master has no command tag of its own for the process data out or its
// valid flag.
func TestPortDeviceTagsAndTypes(t *testing.T) {
	s := pfMaster(t, nil)
	got := map[string]string{}
	for _, tg := range s.Tags() {
		got[tg.Name] = tg.Role + ":" + tg.Type
	}
	for name, want := range map[string]string{
		"M": "input:PEPPERL_FUCHS_ICE3", "LEVEL1": "input:ACME_LEVEL100", "LEVEL1__Identity": "input:INT",
		"LEVEL1__IdentityFault": "input:BOOL", "LEVEL1__Rearm": "output:BOOL", "LEVEL1_Teach": "output:BOOL", "LEVEL1_Mode": "output:USINT", "LEVEL1_Lock": "output:BOOL",
	} {
		if got[name] != want && !strings.HasSuffix(got[name], strings.TrimPrefix(want, "input:")) {
			t.Errorf("tag %s = %q, want %q", name, got[name], want)
		}
	}
	for _, owned := range []string{"M_Port1_PdoBytes", "M_Port1_PdoValid", "M_Port1_PdoU32"} {
		_, has := got[owned]
		if owned == "M_Port1_PdoU32" != has { // the U32 twin is no port's carrier: still the master's
			t.Errorf("master command tag %s present = %v", owned, has)
		}
	}
	// Port 2 is no listed port: its pdo command tags are the master's.
	if _, ok := got["M_Port2_PdoBytes"]; !ok {
		t.Error("an unlisted port's pdo command tag is gone")
	}
	st, err := s.TypesST()
	if err != nil || !strings.Contains(st, "ACME_LEVEL100 : STRUCT") || !strings.Contains(st, "Level : REAL;") || !strings.Contains(st, "PdValid : BOOL;") {
		t.Errorf("types: %v\n%s", err, st)
	}
}

func TestPortDeviceResolveErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		mod  func(*Device)
		want string
	}{
		"a carrier point left out": {func(d *Device) {
			d.Points = []string{"Model", "Port1_VendorID", "Port1_DeviceID", "Port1_PdiValid", "Port1_PdoBytes", "Port1_PdoValid"}
		},
			"leave out Port1_PdiBytes"},
		"the pd-out point left out": {func(d *Device) {
			d.Points = []string{"Port1_PdiBytes", "Port1_VendorID", "Port1_DeviceID", "Port1_PdiValid", "Port1_PdoValid"}
		}, "leave out Port1_PdoBytes"},
		"the id left out": {func(d *Device) {
			d.Points = []string{"Port1_PdiBytes", "Port1_DeviceID", "Port1_PdiValid", "Port1_PdoBytes", "Port1_PdoValid"}
		}, "leave out Port1_VendorID"},
	} {
		d := Device{Name: "M", Profile: "pepperl-fuchs-ice3", Endpoint: "h", Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}}}
		tc.mod(&d)
		if _, err := Resolve(portFS(t, d.Profile), []Device{d}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// Two ports on one IODD share its type; a second device of the type
	// with other members is the check that names both.
	two := Device{Name: "M", Profile: "pepperl-fuchs-ice3", Endpoint: "h",
		Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}, 2: {Name: "LEVEL2", IODD: levelFile}}}
	s, err := Resolve(portFS(t, two.Profile), []Device{two})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, st := range s.types {
		if st.Name == "ACME_LEVEL100" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("two ports on one IODD declare the type %d times", n)
	}
}

// fakeDriver captures what the master's driver is handed.
type fakeDriver struct{ got []nio.Values }

func (f *fakeDriver) WriteOutputs(v nio.Values) error {
	cp := nio.Values{}
	for k, x := range v {
		cp[k] = x
	}
	f.got = append(f.got, cp)
	return nil
}
func (f *fakeDriver) ReadInputs() (nio.Values, error) { return nil, nil }
func (f *fakeDriver) Close() error                    { return nil }

func masterVals(vendor, device int64, image string, valid bool) nio.Values {
	return nio.Values{
		"M.Port1_PdiBytes": image, "M.Port1_VendorID": vendor, "M.Port1_DeviceID": device, "M.Port1_PdiValid": valid,
		"M.Port1_PdoValid": true, // the master's own read of its pd-out-valid flag (a members-mode seed needs it true)
	}
}

func portsOf(t *testing.T, s *Set) *ports {
	t.Helper()
	return newPorts(s.devices[0].ports)
}

func TestPortDeviceReadsAndChecksIdentity(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))

	// Nothing from the master yet: nothing delivered.
	v := nio.Values{}
	ps.take(v)
	if _, ok := v["LEVEL1"]; ok || len(v) != 0 {
		t.Errorf("a port with nothing from the master delivered %v", v)
	}

	// The right device: the struct, identity Ok.
	v = masterVals(levelVendor, levelDevice, levelImage, true)
	ps.take(v)
	st, ok := v["LEVEL1"].(ir.Value)
	if !ok || st.Struct.Name != "ACME_LEVEL100" {
		t.Fatalf("LEVEL1 = %#v", v["LEVEL1"])
	}
	if st.Fld[0].F != -12.5 || st.Fld[1].I != -3 || !st.Fld[2].B || !st.Fld[3].B || st.Fld[4].B || !st.Fld[5].B {
		t.Errorf("members %+v, want Level -12.5, Temperature -3, Ready, SP1, not SP2, PdValid", st.Fld)
	}
	// A first check that is Ok arms the port: no fault.
	if v["LEVEL1__Identity"] != int64(iolink.Ok) || v["LEVEL1__IdentityFault"] != false {
		t.Errorf("identity %v fault %v, want Ok", v["LEVEL1__Identity"], v["LEVEL1__IdentityFault"])
	}
	if q := ps.quality(map[string]nio.Quality{}, nil); len(q) != 0 {
		t.Errorf("a good port has quality %v, want no entry", q)
	}

	// A wrong device: the fault, the old struct kept, the new bytes NOT
	// decoded, quality Bad.
	v = masterVals(levelVendor, levelDevice+100, "00000000", true)
	ps.take(v)
	if v["LEVEL1__Identity"] != int64(iolink.WrongDevice) || v["LEVEL1__IdentityFault"] != true {
		t.Errorf("wrong device: identity %v fault %v", v["LEVEL1__Identity"], v["LEVEL1__IdentityFault"])
	}
	if kept := v["LEVEL1"].(ir.Value); kept.Fld[0].F != -12.5 {
		t.Errorf("the bytes of a wrong device were decoded: Level %v", kept.Fld[0].F)
	}
	if q := ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; q != nio.Bad {
		t.Errorf("wrong device quality %v, want Bad", q)
	}

	// No device (ids 0): the other fault.
	v = masterVals(0, 0, levelImage, true)
	ps.take(v)
	if v["LEVEL1__Identity"] != int64(iolink.NoDevice) || v["LEVEL1__IdentityFault"] != true {
		t.Errorf("no device: identity %v", v["LEVEL1__Identity"])
	}

	// The right one back, but the master says its data is invalid: Bad.
	v = masterVals(levelVendor, levelDevice, levelImage, false)
	ps.take(v)
	if v["LEVEL1__Identity"] != int64(iolink.AwaitingRearm) {
		t.Errorf("identity %v", v["LEVEL1__Identity"])
	}
	if q := ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; q != nio.Bad {
		t.Errorf("invalid process data quality %v, want Bad", q)
	}

	// A short image is a decode fault: Bad, never a partial value.
	v = masterVals(levelVendor, levelDevice, "fe0d", true)
	ps.take(v)
	if q := ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; q != nio.Bad {
		t.Errorf("a short image quality %v, want Bad", q)
	}
}

// Outputs: a port whose first check was not Ok sends nothing until it is
// armed by a pulse on __Rearm, and then the program's current values; a wrong device gets nothing and the
// master's valid flag goes false; the right one back is sent nothing until
// the next pulse, which sends the CURRENT values; the image goes out before
// the flag; a pulse with the wrong device on the port is refused.
func TestPortDeviceOutputsFollowTheGate(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	drv := &fakeDriver{}
	push := func(teach bool, mode int64, lock, rearm bool) (nio.Values, error) {
		t.Helper()
		err := ps.write(drv, nio.Values{"LEVEL1_Teach": teach, "LEVEL1_Mode": mode, "LEVEL1_Lock": lock, "LEVEL1__Rearm": rearm})
		return drv.got[len(drv.got)-1], err
	}
	must := func(teach bool, mode int64, lock, rearm bool) nio.Values {
		t.Helper()
		got, err := push(teach, mode, lock, rearm)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	take := func(device int64) nio.Values {
		v := masterVals(levelVendor, device, levelImage, true)
		ps.take(v)
		return v
	}
	check := func(step string, got nio.Values, image any, valid bool) {
		t.Helper()
		if got["M_Port1_PdoBytes"] != image || got["M_Port1_PdoValid"] != valid {
			t.Errorf("%s: pdo %v valid %v, want %v / %v", step, got["M_Port1_PdoBytes"], got["M_Port1_PdoValid"], image, valid)
		}
		for _, tag := range []string{"LEVEL1_Teach", "LEVEL1_Mode", "LEVEL1_Lock", "LEVEL1__Rearm"} {
			if _, leaked := got[tag]; leaked {
				t.Errorf("%s: the port's tag %s reached the master's driver", step, tag)
			}
		}
	}
	// echo is a read of the master showing image as its pd-out.
	echo := func(image string) {
		v := masterVals(levelVendor, levelDevice, levelImage, true)
		v["M.Port1_PdoBytes"] = image
		ps.take(v)
	}
	identity := func(step string, v nio.Values, want iolink.State, fault bool) {
		t.Helper()
		if v["LEVEL1__Identity"] != int64(want) || v["LEVEL1__IdentityFault"] != fault {
			t.Errorf("%s: identity %v fault %v, want %v / %v", step, v["LEVEL1__Identity"], v["LEVEL1__IdentityFault"], int64(want), fault)
		}
	}
	// The first check is a wrong device, so the port is not armed, and the
	// right one appearing does not arm it: quiet, with the fault active so
	// the operator sees why.
	identity("first check wrong", take(levelDevice+100), iolink.WrongDevice, true)
	identity("right device, unarmed", take(levelDevice), iolink.AwaitingRearm, true)
	check("first push", must(false, 0, false, false), nil, false)
	check("values set, never armed", must(true, 5, true, false), nil, false)

	// The pulse: the current values, the image first and the flag once the
	// master shows the image (#1545).
	check("pulse: image first, flag not yet", must(true, 5, true, true), "8b", false)
	check("no read yet: no flag", must(true, 5, true, true), "8b", false)
	echo("8b")
	check("the master shows it: the flag", must(true, 5, true, true), "8b", true)
	identity("armed", take(levelDevice), iolink.Ok, false)

	// A wrong device: no image, the flag false, and a pulse refused.
	identity("wrong device", take(levelDevice+100), iolink.WrongDevice, true)
	check("wrong device", must(true, 5, true, false), nil, false)
	if got, err := push(true, 5, true, true); err == nil || !strings.Contains(err.Error(), "LEVEL1__Rearm") || !strings.Contains(err.Error(), "WrongDevice") {
		t.Errorf("a pulse with the wrong device on the port: %v, want a refusal naming LEVEL1__Rearm and the state", err)
	} else {
		check("refused pulse", got, nil, false)
	}

	// The program changes its values during the break; the right device is
	// back: quiet, AwaitingRearm, until the next pulse, which sends the
	// values the program holds NOW, not those from before.
	_, _ = push(false, 2, false, false)
	identity("right device back", take(levelDevice), iolink.AwaitingRearm, true)
	check("right device back, no pulse", must(false, 2, false, false), nil, false)
	check("pulse: the current values", must(false, 2, false, true), "04", false)
	echo("04")
	check("and the flag", must(false, 2, false, true), "04", true)
	identity("re-armed", take(levelDevice), iolink.Ok, false)
}

// Without a pd-out-valid point there is no flag to drop: a wrong device on
// the port is sent nothing new, but the master keeps its last image (what
// naut devices show says), and the identity fault is all that tells.
func TestPortDeviceOutputsWithoutAValidFlag(t *testing.T) {
	d := Device{Name: "M", Profile: "ifm-al1590", Endpoint: "h", Params: map[string]string{"location": "X"},
		Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}}}
	s, err := Resolve(portFS(t, d.Profile), []Device{d})
	if err != nil {
		t.Fatal(err)
	}
	ps := portsOf(t, s)
	drv := &fakeDriver{}
	push := func(teach bool, mode int64, lock, rearm bool) nio.Values {
		if err := ps.write(drv, nio.Values{"LEVEL1_Teach": teach, "LEVEL1_Mode": mode, "LEVEL1_Lock": lock, "LEVEL1__Rearm": rearm}); err != nil {
			t.Fatal(err)
		}
		return drv.got[len(drv.got)-1]
	}
	take := func(vendor, device int64) {
		ps.take(nio.Values{"M.Port1_Pdin": "FE0DFFD1", "M.Port1_VendorID": vendor, "M.Port1_DeviceID": device})
	}
	take(levelVendor, levelDevice)
	push(false, 0, false, false)
	got := push(true, 5, true, true)
	if got["M_Port1_Pdout"] != "8B" {
		t.Fatalf("pdout %v, want 8B (this profile's form is hex)", got["M_Port1_Pdout"])
	}
	for k := range got {
		if strings.Contains(k, "Valid") {
			t.Errorf("%s was written: this profile has no pd-out-valid", k)
		}
	}
	take(levelVendor, levelDevice+100)
	if got := push(false, 1, false, false); got["M_Port1_Pdout"] != nil {
		t.Errorf("a wrong device was sent %v", got["M_Port1_Pdout"])
	}
}

// A value that does not fit its item is an error naming the command tag,
// and the push still reaches the master.
func TestPortDeviceRefusesAValueThatDoesNotFit(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	drv := &fakeDriver{}
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	ps.take(v)
	_ = ps.write(drv, nio.Values{"LEVEL1_Teach": false, "LEVEL1_Mode": int64(0), "LEVEL1_Lock": false, "LEVEL1__Rearm": false})
	err := ps.write(drv, nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(9), "LEVEL1_Lock": true, "LEVEL1__Rearm": false})
	if err == nil || !strings.Contains(err.Error(), "LEVEL1_Mode") {
		t.Errorf("Mode 9 (3 bits): %v, want an error naming LEVEL1_Mode", err)
	}
	if len(drv.got) != 2 {
		t.Errorf("the master's driver was handed %d pushes, want 2", len(drv.got))
	}
}

// naut check says which ports cannot be kept from a wrong device: a master
// with no ids cannot tell, and one with no pd-out-valid keeps sending.
func TestPortWarnings(t *testing.T) {
	pf := portWarnings(pfMaster(t, nil).devices[0].ports)
	if len(pf) != 0 {
		t.Errorf("the P+F has ids and a valid flag, yet: %v", pf)
	}
	d := Device{Name: "M", Profile: "ifm-al1590", Endpoint: "h", Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}}}
	s, err := Resolve(portFS(t, d.Profile), []Device{d})
	if err != nil {
		t.Fatal(err)
	}
	got := portWarnings(s.devices[0].ports)
	if len(got) != 1 || !strings.Contains(got[0], "no pd-out-valid") || !strings.Contains(got[0], "LEVEL1") {
		t.Errorf("the ifm has ids but no valid flag: %v", got)
	}
}

// A master profile with no id points is Unchecked: its port is warned
// about, and it is armed by the pulse like any other.
func TestPortWithoutIDsIsUncheckedAndWarned(t *testing.T) {
	raw := builtin(t, "ifm-al1590")
	raw = []byte(strings.NewReplacer(`  vendor-id: "Port{n}_VendorID"`+"\n", "", `  device-id: "Port{n}_DeviceID"`+"\n", "").Replace(string(raw)))
	fsys := fstest.MapFS{"profiles/ifm-al1590.yaml": {Data: raw}}
	ioddRaw, err := os.ReadFile("../iolink/iodd/testdata/" + levelFile)
	if err != nil {
		t.Fatal(err)
	}
	fsys["iodd/"+levelFile] = &fstest.MapFile{Data: ioddRaw}
	s, err := Resolve(fsys, []Device{{Name: "M", Profile: "ifm-al1590", Endpoint: "h", Params: map[string]string{"location": "X"}, Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}}}})
	if err != nil {
		t.Fatal(err)
	}
	w := portWarnings(s.devices[0].ports)
	if len(w) != 2 || !strings.Contains(w[0], "not identity-checked") {
		t.Errorf("warnings %v, want the unchecked port named first", w)
	}
	ps := newPorts(s.devices[0].ports)
	v := nio.Values{"M.Port1_Pdin": "FE0DFFD1"}
	ps.take(v)
	if v["LEVEL1__Identity"] != int64(iolink.Unchecked) || v["LEVEL1__IdentityFault"] != false {
		t.Errorf("identity %v fault %v, want Unchecked and no fault (the first check arms it)", v["LEVEL1__Identity"], v["LEVEL1__IdentityFault"])
	}
	if _, ok := v["LEVEL1"]; !ok {
		t.Error("an unchecked port's data was not decoded")
	}
	drv := &fakeDriver{}
	_ = ps.write(drv, nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false})
	_ = ps.write(drv, nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false})
	if got := drv.got[1]["M_Port1_Pdout"]; got != "8B" {
		t.Errorf("an unchecked port was sent %v on the second push, want 8B (driven as told)", got)
	}
}

// A cold start with the right device on the port, and a takeover (a new
// leader builds new ports and its first check is Ok), arm the port with no
// pulse: the first push sends the program's current values, image first.
func TestPortDeviceColdStartAndTakeoverNeedNoPulse(t *testing.T) {
	s := pfMaster(t, nil)
	for _, start := range []string{"cold start", "takeover"} {
		ps := portsOf(t, s) // a takeover is a new driver: new ports
		v := masterVals(levelVendor, levelDevice, levelImage, true)
		ps.take(v)
		if v["LEVEL1__Identity"] != int64(iolink.Ok) || v["LEVEL1__IdentityFault"] != false {
			t.Errorf("%s: identity %v fault %v, want Ok", start, v["LEVEL1__Identity"], v["LEVEL1__IdentityFault"])
		}
		drv := &fakeDriver{}
		vals := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
		if err := ps.write(drv, vals); err != nil {
			t.Fatal(err)
		}
		// The master's driver records its first push as the state of the
		// world and never sends it: the image waits for the second.
		if got := drv.got[0]; got["M_Port1_PdoBytes"] != nil || got["M_Port1_PdoValid"] != false {
			t.Errorf("%s: first push pdo %v valid %v, want none / false (held back for the driver's baseline)", start, got["M_Port1_PdoBytes"], got["M_Port1_PdoValid"])
		}
		_ = ps.write(drv, vals)
		if got := drv.got[1]; got["M_Port1_PdoBytes"] != "8b" || got["M_Port1_PdoValid"] != false {
			t.Errorf("%s: second push pdo %v valid %v, want 8b / false (the image first)", start, got["M_Port1_PdoBytes"], got["M_Port1_PdoValid"])
		}
		v = masterVals(levelVendor, levelDevice, levelImage, true)
		v["M.Port1_PdoBytes"] = "8b" // the master shows the image
		ps.take(v)
		_ = ps.write(drv, vals)
		if got := drv.got[2]; got["M_Port1_PdoValid"] != true {
			t.Errorf("%s: the flag never followed the image", start)
		}
		// A break seen while running does need the pulse.
		v = masterVals(levelVendor, levelDevice+100, levelImage, true)
		ps.take(v)
		v = masterVals(levelVendor, levelDevice, levelImage, true)
		ps.take(v)
		if v["LEVEL1__Identity"] != int64(iolink.AwaitingRearm) {
			t.Errorf("%s: after a break, identity %v, want AwaitingRearm", start, v["LEVEL1__Identity"])
		}
	}
}

// A port whose IODD has no process data out has no gate, no command tag and
// no __Rearm: nothing to arm, so the identity is plainly Ok.
func TestPortWithoutProcessDataOutHasNoGate(t *testing.T) {
	fsys := portFS(t, "pepperl-fuchs-ice3")
	raw, err := os.ReadFile("../iolink/iodd/testdata/acme-press200-20261118-IODD1.0.1.xml")
	if err != nil {
		t.Fatal(err)
	}
	fsys["iodd/press.xml"] = &fstest.MapFile{Data: raw}
	s, err := Resolve(fsys, []Device{{Name: "M", Profile: "pepperl-fuchs-ice3", Endpoint: "h", Ports: map[int]Port{1: {Name: "PRESS1", IODD: "press.xml"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range s.Tags() {
		if tg.Name == "PRESS1__Rearm" || strings.HasPrefix(tg.Name, "PRESS1_") && tg.Role == "output" {
			t.Errorf("a port with no process data out has the output tag %s", tg.Name)
		}
	}
	ps := portsOf(t, s)
	// press200's image is six octets; the P+F's byte string carries it.
	v := nio.Values{"M.Port1_PdiBytes": "402000008101", "M.Port1_VendorID": int64(65261), "M.Port1_DeviceID": int64(2097153), "M.Port1_PdiValid": true}
	ps.take(v)
	if v["PRESS1__Identity"] != int64(iolink.Ok) || v["PRESS1__IdentityFault"] != false {
		t.Errorf("identity %v fault %v, want Ok (nothing to arm)", v["PRESS1__Identity"], v["PRESS1__IdentityFault"])
	}
	if _, ok := v["PRESS1"]; !ok {
		t.Error("its data was not decoded")
	}
}

// A power-up transient (the port reports no device while it starts), or a
// device plugged into a port that was empty since the start, is not a break:
// the first Ok arms the port with no pulse. A Wrong device before the first
// Ok is, and so is any break after it.
func TestPortDevicePowerUpNoDeviceThenOkIsArmed(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	v := masterVals(0, 0, levelImage, true)
	ps.take(v)
	if v["LEVEL1__Identity"] != int64(iolink.NoDevice) || v["LEVEL1__IdentityFault"] != true {
		t.Errorf("no device yet: identity %v fault %v", v["LEVEL1__Identity"], v["LEVEL1__IdentityFault"])
	}
	v = masterVals(levelVendor, levelDevice, levelImage, true)
	ps.take(v)
	if v["LEVEL1__Identity"] != int64(iolink.Ok) || v["LEVEL1__IdentityFault"] != false {
		t.Errorf("the device appeared: identity %v fault %v, want Ok (armed with no pulse)", v["LEVEL1__Identity"], v["LEVEL1__IdentityFault"])
	}
	// Seen Ok, then no device, then Ok: a break, so it needs the pulse.
	ps.take(masterVals(0, 0, levelImage, true))
	v = masterVals(levelVendor, levelDevice, levelImage, true)
	ps.take(v)
	if v["LEVEL1__Identity"] != int64(iolink.AwaitingRearm) {
		t.Errorf("seen Ok, no device, Ok: identity %v, want AwaitingRearm", v["LEVEL1__Identity"])
	}
	// A Wrong device before the first Ok: needs the pulse once Ok.
	ps2 := portsOf(t, pfMaster(t, nil))
	ps2.take(masterVals(0, 0, levelImage, true))
	ps2.take(masterVals(levelVendor, levelDevice+100, levelImage, true))
	v = masterVals(levelVendor, levelDevice, levelImage, true)
	ps2.take(v)
	if v["LEVEL1__Identity"] != int64(iolink.AwaitingRearm) {
		t.Errorf("no device, wrong, Ok: identity %v, want AwaitingRearm", v["LEVEL1__Identity"])
	}
}

// A screen generated from a device's points never offers to write what has
// no command tag: the master's own process data out (#714).
func TestDevicePointsDoNotOfferWhatHasNoCommandTag(t *testing.T) {
	s := pfMaster(t, nil)
	cmd := map[string]bool{}
	for _, tg := range s.Tags() {
		cmd[tg.Name] = true
	}
	for _, d := range s.DevicePoints() {
		if d.Device != "M" {
			continue
		}
		for _, pt := range d.Points {
			if pt.Writable && !cmd[CommandTag("M", pt.Name)] {
				t.Errorf("point %s is writable here but has no command tag %s", pt.Name, CommandTag("M", pt.Name))
			}
		}
		for _, name := range []string{"Port1_PdoBytes", "Port1_PdoValid"} {
			for _, pt := range d.Points {
				if pt.Name == name && pt.Writable {
					t.Errorf("owned point %s is offered as writable", name)
				}
			}
		}
	}
}
