package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/retain"
)

// A real pair's own re-takeover (#1801): the leader loses its lease and
// wins it again in a new term, the standby down so it never leads in
// between. The leader's takeover goes on from its own memory (its own file
// holds its own last save, nothing carried since): the report says so, and
// a write it took after its last save is kept. The unit tests are
// runtime/selfload_test.go; this one is the wiring (the pair's takeover
// flush, its own retain file).
func TestPairOwnReTakeoverGoesOnFromMemory(t *testing.T) {
	r, dirs := newHandBackRig(t)
	lead := r.leader()
	stand := other(lead)
	file := filepath.Join(dirs[lead], "retain.json")
	r.set(t, lead, "SP", 41.5)
	pairWait(t, lead+"'s save of SP 41.5", 10*time.Second, func() bool {
		return readRetainMaybe(file).Tags["SP"] == 41.5
	})
	r.nodes[stand].crash() // the standby never leads
	before := r.nodes[lead].m.q.Node().Term()
	r.set(t, lead, "SP", 42.5) // taken; the saver may or may not save it first
	r.stopWitness()            // no majority: the lease lapses
	pairWait(t, lead+" to lose its lease", 20*time.Second, func() bool {
		return !r.nodes[lead].m.q.IsLeader() && !r.nodes[lead].rt.Leading()
	})
	r.startWitness(r.wit)
	pairWait(t, lead+" to win the lease again", 30*time.Second, func() bool {
		return r.nodes[lead].m.q.Node().Term() > before && r.nodes[lead].rt.Leading()
	})
	rep := r.nodes[lead].rt.LastTakeover()
	if !rep.RetainFromSelf {
		t.Fatalf("the re-takeover's report %+v: RetainFromSelf false, want a takeover from memory", rep)
	}
	if got := r.get(lead, "SP"); got != "42.5" {
		t.Fatalf("SP = %s after the leader's own re-takeover, want the 42.5 it took", got)
	}
}

// readRetainMaybe is the retain file at path, empty when it cannot be
// read yet.
func readRetainMaybe(path string) retain.State {
	var st retain.State
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}
