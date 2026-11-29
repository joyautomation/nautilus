package main

import (
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// pairMemberProject is hotPairProject with a wired instance whose members
// are memory (#1458 slice 6): SpeedSP retained, given by set:, and Mode
// memory: initial.
func pairMemberProject(a, b, w string) fstest.MapFS {
	fsys := hotPairProject(a, b, w)
	fsys["nautilus.yaml"] = &fstest.MapFile{Data: append(fsys["nautilus.yaml"].Data, []byte(`wirings:
  - type: Tank
    members:
      Mode: { memory: initial }
instances:
  - { name: T1, type: Tank, set: { SpeedSP: 40.0 } }
`)...)}
	fsys["types.st"] = &fstest.MapFile{Data: []byte("TYPE Tank : STRUCT\n  SpeedSP : REAL := 50.0;\n  Mode : INT;\nEND_STRUCT; END_TYPE\n")}
	return fsys
}

func newMemberPairRig(t *testing.T, pmod func(n string, p *project.Project)) *pairRig {
	t.Helper()
	testPairFiles = pairMemberProject
	t.Cleanup(func() { testPairFiles = nil })
	return newPairRigFull(t, pmod, nil)
}

// A redundant pair keeps an instance's retained memory members across a
// takeover (one-struct-model §7): written on the leader, read on the new
// one. A hot takeover carries its memory: initial members too, from the
// image; a cold one, from the standby's retain file, brings back only the
// retained ones, and the initial one starts at its initial value. The
// parameter by path survives with its drift.
func TestPairInstanceMemoryMembersSurviveATakeover(t *testing.T) {
	r := newMemberPairRig(t, nil)
	lead := r.leader()
	stand := other(lead)
	r.inSync(t, stand)
	if got := r.get(lead, "T1.SpeedSP"); got != "40" {
		t.Fatalf("T1.SpeedSP on the leader = %s, want set:'s 40", got)
	}

	// 1. Hot: both members come over.
	r.set(t, lead, "T1.SpeedSP", 61.5)
	r.set(t, lead, "T1.Mode", 7)
	r.imaged(t, lead)
	r.shadowed(t, lead)
	r.nodes[lead].crash()
	if got := r.leader(); got != stand {
		t.Fatalf("after the kill: leader %q, want %s", got, stand)
	}
	pairWait(t, "the new leader's takeover report", 5*time.Second, func() bool {
		s := r.streamStatus(stand)
		return s != nil && s.Takeover != ""
	})
	if s := r.streamStatus(stand); s.Takeover != "hot" {
		t.Fatalf("takeover %q (%s), want hot", s.Takeover, s.TakeoverCold)
	}
	if got := r.get(stand, "T1.SpeedSP"); got != "61.5" {
		t.Errorf("T1.SpeedSP after a hot takeover = %s, want the leader's 61.5", got)
	}
	if got := r.get(stand, "T1.Mode"); got != "7" {
		t.Errorf("T1.Mode after a hot takeover = %s, want the leader's 7 (memory: initial, carried hot)", got)
	}

	// 2. Cold, from the standby's retain file: the old leader returns as
	// the standby and keeps the new leader's images; both stop, and it
	// starts alone.
	lead, stand = stand, lead
	r.restart(stand)
	r.inSync(t, stand)
	r.set(t, lead, "T1.SpeedSP", 62.5)
	r.set(t, lead, "T1.Mode", 8)
	r.imaged(t, lead)
	r.nodes[stand].crash()
	r.nodes[lead].crash()
	r.restart(stand)
	if got := r.leader(); got != stand {
		t.Fatalf("the restarted standby alone: leader %q, want %s", got, stand)
	}
	pairWait(t, "the retained member on the new leader", 5*time.Second, func() bool { return r.get(stand, "T1.SpeedSP") == "62.5" })
	if got := r.get(stand, "T1.Mode"); got != "0" {
		t.Errorf("T1.Mode after a start from the file = %s, want its initial 0 (memory: initial is not retained)", got)
	}
	var p *runtime.Parameter
	for _, x := range r.nodes[stand].rt.Parameters() {
		if x.Name == "T1.SpeedSP" {
			p = &x
		}
	}
	if p == nil || p.State != runtime.ParamPlantAhead || p.Init != 40.0 {
		t.Errorf("the parameter T1.SpeedSP: %+v, want plant-ahead over set:'s 40", p)
	}
}
