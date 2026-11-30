package devbind

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/devprofile"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/iolink"
	"github.com/joyautomation/nautilus/wiring"
)

// #1458 slice 16: an IO-Link port device in members mode is an instance of
// its IODD's type, placed by an iolink-port source that rides the master's
// session; the adapter decodes, checks and gates exactly as in tags mode.

func membersMaster(t *testing.T, mod func(*Device)) *Set {
	t.Helper()
	s := pfMaster(t, mod)
	if err := s.UseMembers(); err != nil {
		t.Fatalf("members mode refused a master with ports: %v", err)
	}
	return s
}

func TestPortWiringProduced(t *testing.T) {
	s := membersMaster(t, nil)
	f, err := s.Wiring()
	if err != nil {
		t.Fatal(err)
	}
	if !f.Produced {
		t.Error("the rows' wiring is not marked produced: wiring.Check would refuse its iolink-port source")
	}
	var port, master *wiring.Wiring
	for i := range f.Wirings {
		switch f.Wirings[i].Type {
		case "ACME_LEVEL100":
			port = &f.Wirings[i]
		case "PEPPERL_FUCHS_ICE3":
			master = &f.Wirings[i]
		}
	}
	if port == nil || master == nil {
		t.Fatalf("wirings %+v, want the master's and the port's", f.Wirings)
	}
	src := port.Sources["port"]
	if src.Driver != wiring.IOLinkPort || src.Keys["master"] != "{master}" || src.Keys["port"] != "{port}" || len(port.Sources) != 1 {
		t.Errorf("port sources %+v, want one iolink-port source keyed by the master and the port", port.Sources)
	}
	for path, want := range map[string]string{
		"Level": "from", "Temperature": "from", "PdValid": "from", "Identity": "from", "IdentityFault": "from",
		"Cmd.Teach": "to", "Cmd.Mode": "to", "Cmd.Lock": "to", "Cmd.Rearm": "to event",
	} {
		m, ok := port.Members[path]
		got := string(m.Kind)
		if m.Event {
			got += " event"
		}
		if !ok || got != want || m.Source != "port" {
			t.Errorf("member %s = %q (source %q), want %s on the port source", path, got, m.Source, want)
		}
	}
	if len(port.Alarms) != 1 || port.Alarms[0].Member != PortIdentityFault || port.Alarms[0].Priority != "high" || port.Alarms[0].Class != "iolink" {
		t.Errorf("port alarms %+v, want the identity fault, high, iolink", port.Alarms)
	}
	var in *wiring.Instance
	for i := range f.Instances {
		if f.Instances[i].Name == "LEVEL1" {
			in = &f.Instances[i]
		}
	}
	if in == nil || in.Wiring != port.Name || in.Params["master"] != "M" || in.Params["port"] != 1 {
		t.Fatalf("port instance %+v", in)
	}
	if f.Instances[0].Name != "M" {
		t.Errorf("instances %v: the master comes before its ports (its companion is theirs)", f.Instances)
	}

	st, err := s.TypesST()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ACME_LEVEL100_Cmd : STRUCT", "Rearm : BOOL;", "Identity : INT;", "IdentityFault : BOOL;", "Cmd : ACME_LEVEL100_Cmd;", "Teach : BOOL;"} {
		if !strings.Contains(st, want) {
			t.Errorf("types lack %q:\n%s", want, st)
		}
	}
	// Rulings A and B of #1549: no port's writable point is a master command,
	// listed or free (pd-out, its valid flag, the ice3's PdoU32 twin); the
	// ice3 has no other writable point, so the master has no Cmd at all.
	if strings.Contains(st, "PEPPERL_FUCHS_ICE3_Cmd") || strings.Contains(st, "Cmd : PEPPERL_FUCHS_ICE3_Cmd") {
		t.Errorf("the master still has commands:\n%s", st)
	}
	for k := range master.Members {
		if strings.HasPrefix(k, "Cmd.") {
			t.Errorf("the master's wiring commands %s", k)
		}
	}
	for _, k := range []string{"Port2_PdoBytes", "Port1_PdoU32", "Port2_PdoU32", "Port2_PdoValid"} {
		if m, ok := master.Members[k]; !ok || m.Kind != wiring.From {
			t.Errorf("a port's %s is no longer read: %+v", k, m)
		}
	}
	if strings.Count(st, "ACME_LEVEL100 : STRUCT") != 1 {
		t.Errorf("the port type is declared %d times", strings.Count(st, "ACME_LEVEL100 : STRUCT"))
	}
}

func TestPortMembersRefusals(t *testing.T) {
	s := pfMaster(t, nil)
	s.devices[0].ports[0].dev.Commands[0].Name = "Rearm"
	if err := s.UseMembers(); err == nil || !strings.Contains(err.Error(), "LEVEL1") || !strings.Contains(err.Error(), "Cmd.Rearm") {
		t.Errorf("a command named Rearm: %v", err)
	}
	if s.Members() {
		t.Error("the set is in members mode after a refusal")
	}
	s = pfMaster(t, nil)
	s.devices[0].ports[0].dev.Members[0].Name = "identityfault"
	if err := s.UseMembers(); err == nil || !strings.Contains(err.Error(), "identityfault") {
		t.Errorf("an item named IdentityFault: %v", err)
	}
	// Two rows of one profile whose ports drive different points share one
	// type (ruling A: no port's pd-out is a master command), so members mode
	// takes them.
	two := []Device{
		{Name: "M", Profile: "pepperl-fuchs-ice3", Endpoint: "h", Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}}},
		{Name: "N", Profile: "pepperl-fuchs-ice3", Endpoint: "i"},
	}
	s2, err := Resolve(portFS(t, "pepperl-fuchs-ice3"), two)
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.UseMembers(); err != nil {
		t.Errorf("two rows, a port on one: %v", err)
	}
	if _, err := s2.TypesST(); err != nil {
		t.Error(err)
	}
}

// Reading: per member key, the identity check in its members, quality Bad
// on the items (never on Identity) while the device is wrong; nothing under
// the tags mode's names.
func TestPortMembersReadAndQuality(t *testing.T) {
	ps := newPorts(membersMaster(t, nil).devices[0].ports)
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	ps.take(v)
	ps.seed(nio.Values{"M__Online": true, "M.Port1_PdoBytes": "00", "M.Port1_PdoValid": true}, nil) // seeded: Identity is the check's
	if v["LEVEL1.Level"] == nil || v["LEVEL1.Identity"] != int64(iolink.Ok) || v["LEVEL1.IdentityFault"] != false {
		t.Fatalf("delivery %v", v)
	}
	for _, legacy := range []string{"LEVEL1", "LEVEL1__Identity", "LEVEL1__IdentityFault"} {
		if _, ok := v[legacy]; ok {
			t.Errorf("members mode delivered the tags mode's %s", legacy)
		}
	}
	if q := ps.quality(map[string]nio.Quality{}, nil); len(q) != 0 {
		t.Errorf("a good port: %v", q)
	}
	v = masterVals(levelVendor, levelDevice+100, "00000000", true)
	ps.take(v)
	q := ps.quality(map[string]nio.Quality{}, nil)
	for _, k := range []string{"LEVEL1.Level", "LEVEL1.Temperature", "LEVEL1.PdValid"} {
		if q[k] != nio.Bad {
			t.Errorf("wrong device: %s quality %v, want Bad", k, q[k])
		}
	}
	for _, k := range []string{"LEVEL1.Identity", "LEVEL1.IdentityFault"} {
		if _, said := q[k]; said {
			t.Errorf("wrong device: %s quality %v, want Good (it is the check's own answer)", k, q[k])
		}
	}
	if v["LEVEL1.IdentityFault"] != true {
		t.Errorf("wrong device: fault %v", v["LEVEL1.IdentityFault"])
	}
}

// Writing in members mode: only <Port>.Cmd.* reach the gate, the image
// lands on the master's hidden binding, a level forced before the rearm or
// with a wrong device never gets past the gate, and Rearm is a press: a
// TRUE held on every push re-arms once, not each time the device is right.
func TestPortMembersOutputsFollowTheGate(t *testing.T) {
	ps := newPorts(membersMaster(t, nil).devices[0].ports)
	drv := &fakeDriver{}
	take := func(device int64) {
		v := masterVals(levelVendor, device, levelImage, true)
		v["M__Online"], v["M.Port1_PdoBytes"] = true, "00" // the session's read: the seed
		ps.take(v)
		ps.seed(v, nil)
	}
	push := func(v nio.Values) (nio.Values, error) {
		t.Helper()
		err := ps.write(drv, v)
		return drv.got[len(drv.got)-1], err
	}
	cmd := func(teach bool, mode int64, lock bool) nio.Values {
		return nio.Values{"LEVEL1.Cmd.Teach": teach, "LEVEL1.Cmd.Mode": mode, "LEVEL1.Cmd.Lock": lock}
	}
	with := func(v nio.Values, k string, x any) nio.Values { v[k] = x; return v }
	image := func(step string, got nio.Values, want any, valid bool) {
		t.Helper()
		if got["M.Cmd.Port1_PdoBytes"] != want || got["M.Cmd.Port1_PdoValid"] != valid {
			t.Errorf("%s: pdo %v valid %v, want %v / %v", step, got["M.Cmd.Port1_PdoBytes"], got["M.Cmd.Port1_PdoValid"], want, valid)
		}
		for k := range got {
			if strings.HasPrefix(k, "LEVEL1.") {
				t.Errorf("%s: the port's %s reached the master's driver", step, k)
			}
		}
		for _, k := range []string{"M_Port1_PdoBytes", "M_Port1_PdoValid"} {
			if _, ok := got[k]; ok {
				t.Errorf("%s: the tags mode's %s was handed in members mode", step, k)
			}
		}
	}

	take(levelDevice + 100) // a wrong device first: not armed
	take(levelDevice)
	got, _ := push(cmd(true, 5, true)) // the driver's baseline push
	image("baseline", got, nil, false)
	got, _ = push(cmd(true, 5, true))
	image("forced level, never armed", got, nil, false)

	// The tags mode's names change nothing (ruling 1): no gate, no image.
	got, _ = push(nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1__Rearm": true})
	image("legacy names", got, nil, false)
	if got["LEVEL1_Teach"] != true {
		t.Error("the legacy name was taken out of the push: members mode must leave it to whatever binds it, never the gate")
	}

	// Rearm: one press; the image first, the flag a push later.
	got, err := push(with(cmd(true, 5, true), "LEVEL1.Cmd.Rearm", true))
	if err != nil {
		t.Fatal(err)
	}
	image("press", got, "8b", false)
	shown := masterVals(levelVendor, levelDevice, levelImage, true)
	shown["M__Online"], shown["M.Port1_PdoBytes"] = true, "8b" // the master shows it (#1545)
	ps.take(shown)
	got, _ = push(nio.Values{}) // nothing written this scan: absent is unchanged
	image("flag", got, "8b", true)

	// A wrong device: nothing, the flag down, a TRUE held through it is the
	// same press, never a re-arm when the right one is back.
	take(levelDevice + 100)
	got, _ = push(with(cmd(false, 2, false), "LEVEL1.Cmd.Rearm", true))
	image("wrong device, Rearm held TRUE", got, nil, false)
	take(levelDevice)
	for i := 0; i < 3; i++ {
		got, _ = push(with(cmd(false, 2, false), "LEVEL1.Cmd.Rearm", true))
		image("right device back, Rearm still TRUE", got, nil, false)
	}
	take(levelDevice)
	got, _ = push(nio.Values{})
	image("still waiting for a press", got, nil, false)
	// Release hands FALSE, then a press: the current values.
	_, _ = push(nio.Values{"LEVEL1.Cmd.Rearm": false})
	got, _ = push(nio.Values{"LEVEL1.Cmd.Rearm": true})
	image("new press", got, "04", false)
}

func TestWiredMasterBindsItsPortsOutputHidden(t *testing.T) {
	s := membersMaster(t, nil)
	got := map[string]bool{}
	for _, b := range s.PortOutBindings("M") {
		got[b.Name] = b.Writable
	}
	if len(got) != 2 || !got["M.Cmd.Port1_PdoBytes"] || !got["M.Cmd.Port1_PdoValid"] {
		t.Errorf("hidden bindings %v, want port 1's pdo and its valid flag, writable", got)
	}
	if b := s.PortOutBindings("N"); b != nil {
		t.Errorf("a session that is no master: %v", b)
	}
	if b := pfMaster(t, nil).PortOutBindings("M"); b != nil {
		t.Errorf("tags mode: %v (the master's own command bindings carry it there)", b)
	}
}

// Ruling B: in members mode an item no push has handed takes what the
// master's pd-out read shows in this session, so a start or a takeover never
// changes a live output nobody asked to change. Until that read, the port
// sends nothing (neither image nor flag) and its Identity is not Good.
func TestPortMembersSeedFromTheMaster(t *testing.T) {
	ps := newPorts(membersMaster(t, nil).devices[0].ports)
	drv := &fakeDriver{}
	read := func(online bool, pdo any) nio.Values {
		v := masterVals(levelVendor, levelDevice, levelImage, true)
		v["M__Online"] = online
		if pdo != nil {
			v["M.Port1_PdoBytes"] = pdo
		}
		ps.take(v)
		ps.seed(v, nil)
		return v
	}
	push := func(v nio.Values) nio.Values {
		t.Helper()
		if _, ok := v["LEVEL1.Cmd.Mode"]; !ok && len(drv.got) > 0 {
			// Mode, once written, rides every push (the runtime's push map),
			// so it is handed again after an outage forgot it.
			v = nio.Values{"LEVEL1.Cmd.Mode": int64(2)}
		}
		if err := ps.write(drv, v); err != nil {
			t.Fatal(err)
		}
		return drv.got[len(drv.got)-1]
	}
	quiet := func(step string, got nio.Values) {
		t.Helper()
		if v, sent := got["M.Cmd.Port1_PdoBytes"]; sent {
			t.Errorf("%s: the image %v was sent before the seed", step, v)
		}
		if got["M.Cmd.Port1_PdoValid"] == true {
			t.Errorf("%s: the flag went up before the seed", step)
		}
		if ps.wantsPush() {
			t.Errorf("%s: asks for a push while waiting for the seed", step)
		}
		if q := ps.quality(map[string]nio.Quality{}, nil)["LEVEL1.Identity"]; q == nio.Good {
			t.Errorf("%s: Identity reads Good while the port sends nothing", step)
		}
	}

	// The right device, armed by its first check, but no pd-out read yet.
	read(true, nil)
	quiet("baseline, no read", push(nio.Values{"LEVEL1.Cmd.Mode": int64(2)}))
	quiet("Mode handed, no read", push(nio.Values{}))
	// A read with the session down is no seed.
	read(false, "81")
	quiet("session down", push(nio.Values{}))
	// A Stale read is no seed either.
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M__Online"], v["M.Port1_PdoBytes"] = true, "81"
	ps.take(v)
	ps.seed(v, map[string]nio.Quality{"M.Port1_PdoBytes": nio.Stale})
	quiet("stale read", push(nio.Values{}))

	// The late read: the device holds Teach and Lock (81). Mode was handed
	// (2), so the image is the device's Teach and Lock with the program's
	// Mode: 85. Teach and Lock never move.
	read(true, "81")
	if !ps.wantsPush() {
		t.Error("seeded and armed, but no push asked")
	}
	got := push(nio.Values{})
	if got["M.Cmd.Port1_PdoBytes"] != "85" {
		t.Errorf("after the seed: pdo %v, want 85 (the device's Teach and Lock, the program's Mode)", got["M.Cmd.Port1_PdoBytes"])
	}
	read(true, "85") // the master shows the image (#1545)
	if got = push(nio.Values{}); got["M.Cmd.Port1_PdoValid"] != true {
		t.Errorf("the flag after the image: %v", got["M.Cmd.Port1_PdoValid"])
	}
	if q, said := ps.quality(map[string]nio.Quality{}, nil)["LEVEL1.Identity"]; said && q != nio.Good {
		t.Errorf("seeded: Identity quality %v", q)
	}

	// The session drops and comes back: seeded again from a fresh read, never
	// from the one before; nothing is sent in between.
	read(false, "81")
	quiet("reconnecting", push(nio.Values{}))
	read(true, "01") // the device now holds Teach only
	if got = push(nio.Values{}); got["M.Cmd.Port1_PdoBytes"] != "05" {
		t.Errorf("after the reconnect: pdo %v, want 05 (the fresh read's Teach, the program's Mode)", got["M.Cmd.Port1_PdoBytes"])
	}
}

// A port that was seeded and sends the device's own image changes nothing
// on the wire: no program has written any item, so the image is the one
// the device holds.
func TestPortMembersSeedSendsWhatTheDeviceHolds(t *testing.T) {
	ps := newPorts(membersMaster(t, nil).devices[0].ports)
	drv := &fakeDriver{}
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M__Online"], v["M.Port1_PdoBytes"] = true, "8b"
	ps.take(v)
	_ = ps.write(drv, nio.Values{}) // the baseline
	ps.seed(v, nil)                 // the read arrives late
	if err := ps.write(drv, nio.Values{}); err != nil {
		t.Fatal(err)
	}
	if got := drv.got[len(drv.got)-1]["M.Cmd.Port1_PdoBytes"]; got != "8b" {
		t.Errorf("pdo %v, want 8b: the device's own image, no change", got)
	}
}

// A master that holds no process data out for the port (an empty read: it
// was never written) seeds it with nothing to keep: the items nobody handed
// are the gate's zero, as tags mode sends them, and the port sends.
func TestPortMembersEmptyReadSeedsZero(t *testing.T) {
	ps := newPorts(membersMaster(t, nil).devices[0].ports)
	drv := &fakeDriver{}
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M__Online"], v["M.Port1_PdoBytes"] = true, ""
	ps.take(v)
	ps.seed(v, nil)
	_ = ps.write(drv, nio.Values{"LEVEL1.Cmd.Mode": int64(2)}) // the baseline
	if err := ps.write(drv, nio.Values{}); err != nil {
		t.Fatal(err)
	}
	if got := drv.got[len(drv.got)-1]["M.Cmd.Port1_PdoBytes"]; got != "04" {
		t.Errorf("pdo %v, want 04 (Mode 2, the rest zero)", got)
	}
}

// Ruling A of #1549: a seed is taken only over a master flag that reads
// true. Under a false flag the image is nobody's live output, so the items
// nobody handed are the gate's zero; a profile with no flag point cannot
// tell, and seeds from the read.
func TestPortMembersSeedOnlyOverAValidFlag(t *testing.T) {
	run := func(t *testing.T, ps *ports, vals nio.Values, pdo string) any {
		t.Helper()
		drv := &fakeDriver{}
		ps.take(vals)
		ps.seed(vals, nil)
		_ = ps.write(drv, nio.Values{}) // the baseline
		if err := ps.write(drv, nio.Values{}); err != nil {
			t.Fatal(err)
		}
		return drv.got[len(drv.got)-1][pdo]
	}
	t.Run("flag true seeds", func(t *testing.T) {
		v := masterVals(levelVendor, levelDevice, levelImage, true)
		v["M__Online"], v["M.Port1_PdoBytes"], v["M.Port1_PdoValid"] = true, "8b", true
		if got := run(t, newPorts(membersMaster(t, nil).devices[0].ports), v, "M.Cmd.Port1_PdoBytes"); got != "8b" {
			t.Errorf("pdo %v, want 8b (the device's image)", got)
		}
	})
	t.Run("flag false gives zero", func(t *testing.T) {
		v := masterVals(levelVendor, levelDevice, levelImage, true)
		v["M__Online"], v["M.Port1_PdoBytes"], v["M.Port1_PdoValid"] = true, "8b", false
		if got := run(t, newPorts(membersMaster(t, nil).devices[0].ports), v, "M.Cmd.Port1_PdoBytes"); got != "00" {
			t.Errorf("pdo %v, want 00 (an image under a false flag is nobody's)", got)
		}
	})
	t.Run("no flag point seeds", func(t *testing.T) {
		d := Device{Name: "M", Profile: "ifm-al1590", Endpoint: "h", Params: map[string]string{"location": "X"},
			Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}}}
		s, err := Resolve(portFS(t, d.Profile), []Device{d})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.UseMembers(); err != nil {
			t.Fatal(err)
		}
		v := nio.Values{"M.Port1_Pdin": "FE0DFFD1", "M.Port1_VendorID": int64(levelVendor), "M.Port1_DeviceID": int64(levelDevice),
			"M__Online": true, "M.Port1_Pdout": "8B"}
		if got := run(t, newPorts(s.devices[0].ports), v, "M.Cmd.Port1_Pdout"); got != "8B" {
			t.Errorf("pdo %v, want 8B (no flag point: the read seeds)", got)
		}
	})
}

// Fable's re-lead (#1549 finding 1): a gate open again (a takeover after a
// switchover, and back) ends what this adapter handed and seeded. The
// operator's Mode 2 from the earlier leadership is not sent again: the seed
// comes from the master's current read (the other leader's image), and
// nothing goes out until it does.
func TestPortMembersReleadForgetsTheEarlierLeadership(t *testing.T) {
	ps := newPorts(membersMaster(t, nil).devices[0].ports)
	epoch := uint64(1)
	ps.session, ps.sessionAt = func() uint64 { return epoch }, 1
	drv := &fakeDriver{}
	read := func(pdo string) {
		v := masterVals(levelVendor, levelDevice, levelImage, true)
		v["M__Online"], v["M.Port1_PdoBytes"] = true, pdo
		ps.take(v)
		ps.seed(v, nil)
	}
	push := func(v nio.Values) nio.Values {
		_ = ps.write(drv, v)
		return drv.got[len(drv.got)-1]
	}
	read("81")
	push(nio.Values{"LEVEL1.Cmd.Mode": int64(2)}) // baseline; the operator's Mode 2
	if got := push(nio.Values{}); got["M.Cmd.Port1_PdoBytes"] != "85" {
		t.Fatalf("the premise: 85 sent, got %v", got["M.Cmd.Port1_PdoBytes"])
	}
	// A switchover and back: the other leader drove 01 (Teach only).
	epoch++
	read("01")
	got := push(nio.Values{}) // the runtime hands nothing in the new leadership
	if got["M.Cmd.Port1_PdoBytes"] == "85" {
		t.Fatal("the earlier leadership's Mode 2 (85) was sent again")
	}
	if got["M.Cmd.Port1_PdoBytes"] != "01" {
		t.Errorf("after the re-lead: pdo %v, want 01 (the master's current image)", got["M.Cmd.Port1_PdoBytes"])
	}
}

// Fable's finding 3: a port waiting for its seed still takes a flag left up
// down (and asks for that push); only the image and a flag going up wait.
func TestPortMembersUnseededDropsTheFlag(t *testing.T) {
	ps := newPorts(membersMaster(t, nil).devices[0].ports)
	drv := &fakeDriver{}
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M__Online"], v["M.Port1_PdoBytes"] = true, "8b"
	ps.take(v)
	ps.seed(v, nil)
	_ = ps.write(drv, nio.Values{}) // baseline
	_ = ps.write(drv, nio.Values{}) // 8b
	ps.take(v)
	if got := func() any { _ = ps.write(drv, nio.Values{}); return drv.got[len(drv.got)-1]["M.Cmd.Port1_PdoValid"] }(); got != true {
		t.Fatalf("the premise: the flag up, %v", got)
	}
	// The session drops and comes back with a pd-out that cannot be read back.
	v["M__Online"] = false
	ps.take(v)
	ps.seed(v, nil)
	v["M__Online"], v["M.Port1_PdoBytes"] = true, "8b8b8b" // not one octet
	ps.take(v)
	ps.seed(v, nil)
	if !ps.wantsPush() {
		t.Fatal("an unseeded port with its flag up asks for no push")
	}
	got := func() nio.Values { _ = ps.write(drv, nio.Values{}); return drv.got[len(drv.got)-1] }()
	if got["M.Cmd.Port1_PdoValid"] != false {
		t.Errorf("the flag %v, want false", got["M.Cmd.Port1_PdoValid"])
	}
	if _, sent := got["M.Cmd.Port1_PdoBytes"]; sent {
		t.Error("an image went out before the seed")
	}
}

// A port's points are those named with the iolink: block's per-port prefix
// ("Port{n}_"), and Port1 is not Port10. Members mode lists every writable
// one of every port as a path naut check names the fix for.
func TestPortPointsByPrefix(t *testing.T) {
	s := membersMaster(t, nil)
	d := s.devices[0]
	if p := portPrefix(d.prof.IOLink); p != "Port{n}_" {
		t.Fatalf("prefix %q", p)
	}
	for name, want := range map[string]int{"Port1_PdoU32": 1, "Port8_PdoBytes": 8, "Port1_Mode": 1, "Model": 0, "Port10_PdoU32": 0, "Port1": 0} {
		n, ok := d.portOf(name)
		if want == 0 && ok || want != 0 && (!ok || n != want) {
			t.Errorf("portOf(%s) = %d, %v; want %d", name, n, ok, want)
		}
	}
	got := map[string]int{}
	for _, p := range s.PortOutPaths() {
		got[p.Path] = p.Port
	}
	for _, path := range []string{"M.Cmd.Port1_PdoU32", "M.Cmd.Port3_PdoBytes", "M.Cmd.Port8_PdoValid"} {
		if got[path] == 0 {
			t.Errorf("PortOutPaths lacks %s: %v", path, got)
		}
	}
	if len(got) != 24 {
		t.Errorf("%d paths, want 24 (PdoBytes, PdoU32, PdoValid on 8 ports)", len(got))
	}
}

// A master that never answered: the port's items are NotConnected, and the
// wait for the seed does not make its Identity Stale (the root rolls up to
// NotConnected, as tags mode reads), only once the master has delivered.
func TestPortMembersNeverAnsweredIsNotConnected(t *testing.T) {
	ps := newPorts(membersMaster(t, nil).devices[0].ports)
	in := map[string]nio.Quality{"M.Port1_PdiBytes": nio.NotConnected, "M.Port1_VendorID": nio.NotConnected, "M.Port1_DeviceID": nio.NotConnected, "M.Port1_PdiValid": nio.NotConnected}
	ps.take(nio.Values{})
	q := ps.quality(in, nil)
	if q["LEVEL1.Level"] != nio.NotConnected {
		t.Errorf("items %v, want NotConnected", q["LEVEL1.Level"])
	}
	if _, said := q["LEVEL1.Identity"]; said {
		t.Errorf("Identity %v before the master ever answered, want no entry", q["LEVEL1.Identity"])
	}
	v := masterVals(levelVendor, levelDevice, levelImage, true) // it answers, no pd-out read yet
	ps.take(v)
	if got := ps.quality(map[string]nio.Quality{}, nil)["LEVEL1.Identity"]; got != nio.Stale {
		t.Errorf("answered, waiting for the seed: Identity %v, want Stale", got)
	}
}

// A re-lead onto a master whose flag reads false: the earlier leadership's
// values are forgotten in the gate too, so the image is the gate's zero, not
// the operator's old Mode 2.
func TestPortMembersReleadOverAFalseFlagSendsZero(t *testing.T) {
	ps := newPorts(membersMaster(t, nil).devices[0].ports)
	epoch := uint64(1)
	ps.session, ps.sessionAt = func() uint64 { return epoch }, 1
	drv := &fakeDriver{}
	read := func(pdo string, valid bool) {
		v := masterVals(levelVendor, levelDevice, levelImage, true)
		v["M__Online"], v["M.Port1_PdoBytes"], v["M.Port1_PdoValid"] = true, pdo, valid
		ps.take(v)
		ps.seed(v, nil)
	}
	push := func(v nio.Values) nio.Values { _ = ps.write(drv, v); return drv.got[len(drv.got)-1] }
	read("81", true)
	push(nio.Values{"LEVEL1.Cmd.Mode": int64(2)})
	if got := push(nio.Values{}); got["M.Cmd.Port1_PdoBytes"] != "85" {
		t.Fatalf("the premise: 85, got %v", got["M.Cmd.Port1_PdoBytes"])
	}
	epoch++
	read("81", false) // the other leader left the master's flag down
	if got := push(nio.Values{}); got["M.Cmd.Port1_PdoBytes"] != "00" {
		t.Errorf("after the re-lead over a false flag: pdo %v, want 00 (nobody's values)", got["M.Cmd.Port1_PdoBytes"])
	}
}

// The per-port prefix with no separator after {n}: Port1 is not Port10.
func TestPortOfWithoutASeparator(t *testing.T) {
	d := &device{prof: &devprofile.Profile{IOLink: &devprofile.IOLinkSpec{Ports: 12,
		PDIn: &devprofile.PDCarrier{Point: "P{n}In"}, VendorID: "P{n}Vid", DeviceID: "P{n}Did"}}}
	for name, want := range map[string]int{"P1In": 1, "P10In": 10, "P12Vid": 12, "P13In": 0, "P1": 1} {
		n, ok := d.portOf(name)
		if want == 0 && ok || want != 0 && (!ok || n != want) {
			t.Errorf("portOf(%s) = %d, %v; want %d", name, n, ok, want)
		}
	}
}

// Fable's re-check of #1549: a lost session makes the port lower its flag,
// the driver flushes that before its first read, and the seed then reads the
// flag false. The false is the port's own lowering, not "nobody's image":
// the items nobody handed keep what the device holds (85, not 04). A gate
// that opened again (another leadership) forgets that, as ruled.
func TestPortMembersOwnLoweringIsNoFalseFlag(t *testing.T) {
	setup := func(t *testing.T) (*ports, func(online bool, pdo string, valid bool), func() nio.Values, *uint64) {
		ps := newPorts(membersMaster(t, nil).devices[0].ports)
		reopens := new(uint64)
		ps.reopens, ps.reopensAt = func() uint64 { return *reopens }, 0
		drv := &fakeDriver{}
		read := func(online bool, pdo string, valid bool) {
			v := masterVals(levelVendor, levelDevice, levelImage, true)
			v["M__Online"], v["M.Port1_PdoBytes"], v["M.Port1_PdoValid"] = online, pdo, valid
			ps.take(v)
			ps.seed(v, nil)
		}
		// Mode, once written, rides every push (the runtime's push map).
		push := func() nio.Values {
			_ = ps.write(drv, nio.Values{"LEVEL1.Cmd.Mode": int64(2)})
			return drv.got[len(drv.got)-1]
		}
		read(true, "81", true)
		_ = ps.write(drv, nio.Values{"LEVEL1.Cmd.Mode": int64(2)}) // baseline; Mode handed
		if got := push(); got["M.Cmd.Port1_PdoBytes"] != "85" {
			t.Fatalf("the premise: 85, got %v", got["M.Cmd.Port1_PdoBytes"])
		}
		read(true, "85", true)
		if got := push(); got["M.Cmd.Port1_PdoValid"] != true {
			t.Fatalf("the premise: the flag up, %v", got["M.Cmd.Port1_PdoValid"])
		}
		read(false, "85", true) // the session drops
		if got := push(); got["M.Cmd.Port1_PdoValid"] != false {
			t.Fatalf("the premise: the flag lowered, %v", got["M.Cmd.Port1_PdoValid"])
		}
		return ps, read, push, reopens
	}
	t.Run("a lost session", func(t *testing.T) {
		_, read, push, _ := setup(t)
		read(true, "85", false) // back: the master shows the port's own lowering
		if got := push(); got["M.Cmd.Port1_PdoBytes"] != "85" {
			t.Errorf("after the outage: pdo %v, want 85 (Teach and Lock kept)", got["M.Cmd.Port1_PdoBytes"])
		}
	})
	t.Run("another leadership", func(t *testing.T) {
		_, read, push, reopens := setup(t)
		*reopens++ // a takeover meanwhile: the false may be another writer's
		read(true, "85", false)
		if got := push(); got["M.Cmd.Port1_PdoBytes"] != "04" {
			t.Errorf("after a re-lead over a false flag: pdo %v, want 04 (ruling A(i): nobody's image; Mode was handed)", got["M.Cmd.Port1_PdoBytes"])
		}
	})
}
