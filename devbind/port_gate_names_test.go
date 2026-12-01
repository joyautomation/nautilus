package devbind

import (
	"strings"
	"testing"
	"testing/fstest"

	nio "github.com/joyautomation/nautilus/io"
)

// Only the gate writes a port's process data out and its valid flag
// (#1550). With the P+F profile the twins catch a project's own tags under
// those names by their Port{n}_ prefix, so the unconditional deletes in
// ports.transform went untested (#1568). Here the master's pd-out points
// have no such prefix (PdoBytes{n}, PdoValid{n}), so only those deletes
// keep a project's own value off the wire: with a wrong device the gate has
// no image to send, and nothing of the project's may reach the master.
func TestPortGateNamesWithoutThePortPrefix(t *testing.T) {
	fsys := portFS(t, "pepperl-fuchs-ice3")
	prof := string(fsys["profiles/pepperl-fuchs-ice3.yaml"].Data)
	renamed := strings.NewReplacer("Port{n}_PdoBytes", "PdoBytes{n}", "Port{n}_PdoValid", "PdoValid{n}").Replace(prof)
	if renamed == prof || strings.Contains(renamed, "Port{n}_PdoBytes") {
		t.Fatal("the P+F profile's pd-out points were not renamed")
	}
	fsys["profiles/pepperl-fuchs-ice3.yaml"] = &fstest.MapFile{Data: []byte(renamed)}
	s, err := Resolve(fsys, []Device{{Name: "M", Profile: "pepperl-fuchs-ice3", Endpoint: "h", Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tw := range s.TwinTags() {
		if tw.Tag == "M_PdoBytes1" || tw.Tag == "M_PdoValid1" {
			t.Fatalf("%s is a twin here; the test needs the gate's names outside the twins", tw.Tag)
		}
	}
	ps := portsOf(t, s)
	ps.twins = s.devices[0].twinStates()
	vals := masterVals(levelVendor, levelDevice+100, levelImage, true) // a wrong device: no image to send
	delete(vals, "M.Port1_PdoValid")
	vals["M.PdoValid1"] = true
	ps.take(vals)
	drv := &fakeDriver{}
	_ = ps.write(drv, nio.Values{"LEVEL1_Teach": false, "LEVEL1_Mode": int64(0), "LEVEL1_Lock": false, "LEVEL1__Rearm": false,
		"M_PdoBytes1": "ff", "M_PdoValid1": true}) // the project's own, under the gate's names
	got := drv.got[len(drv.got)-1]
	if v, sent := got["M_PdoBytes1"]; sent && v == "ff" {
		t.Error("a project's own value under the gate's pd-out name reached the master")
	}
	if v, sent := got["M_PdoValid1"]; sent && v == true {
		t.Error("a project's own TRUE under the gate's valid-flag name reached the master, with a wrong device")
	}

	// Members mode (keys M.Cmd.<point>), before the port is seeded from
	// the master: the gate
	// sends no image and leaves its flag alone, so only the delete keeps
	// the project's own TRUE under the flag's name off the wire.
	if err := s.UseMembers(); err != nil {
		t.Fatal(err)
	}
	ps = portsOf(t, s)
	drv = &fakeDriver{}
	_ = ps.write(drv, nio.Values{"M.Cmd.PdoBytes1": "ff", "M.Cmd.PdoValid1": true})
	got = drv.got[len(drv.got)-1]
	if v, sent := got["M.Cmd.PdoValid1"]; sent && v == true {
		t.Error("members mode, unseeded: a project's own TRUE under the gate's valid-flag name reached the master")
	}
	if v, sent := got["M.Cmd.PdoBytes1"]; sent && v == "ff" {
		t.Error("members mode, unseeded: a project's own value under the gate's pd-out name reached the master")
	}
}
