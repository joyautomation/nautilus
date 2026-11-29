package runtime

import (
	"errors"
	"sort"
	"sync"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
)

// fakeChild is a driver in a set that delivers vals, or fails while down
// (the way the Siemens facade fails before its first read).
type fakeChild struct {
	mu     sync.Mutex
	names  []string
	vals   nio.Values
	down   bool
	online []string // OnlineTags, when set
}

func (c *fakeChild) set(k string, v any) { c.mu.Lock(); c.vals[k] = v; c.mu.Unlock() }
func (c *fakeChild) setDown(d bool)      { c.mu.Lock(); c.down = d; c.mu.Unlock() }
func (c *fakeChild) ReadInputs() (nio.Values, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.down {
		return nil, errors.New("not read yet (the device is unreachable)")
	}
	out := nio.Values{}
	for k, v := range c.vals {
		out[k] = v
	}
	return out, nil
}
func (c *fakeChild) WriteOutputs(nio.Values) error { return nil }
func (c *fakeChild) InputNames() []string {
	out := append([]string(nil), c.names...)
	sort.Strings(out)
	return out
}
func (c *fakeChild) OutputNames() []string { return nil }

type taggedChild struct{ *fakeChild }

func (c taggedChild) OnlineTags() []string { return c.online }

// partialRig is a runtime over a set of two children: plant (PV, its
// companion Plant__Online) and s7 (Level, Running, its companion
// S7__Online), every one a Comms input.
func partialRig(t *testing.T) (*Runtime, *fakeChild, *fakeChild) {
	t.Helper()
	plant := &fakeChild{names: []string{"PV", "Plant__Online"}, vals: nio.Values{"PV": int64(10), "Plant__Online": true}}
	s7 := &fakeChild{names: []string{"Level", "Running", "S7__Online"}, vals: nio.Values{"Level": 5.0, "Running": true, "S7__Online": true}}
	m, err := nio.NewMulti(nio.NamedDriver{Name: "plant", Driver: plant}, nio.NamedDriver{Name: "s7", Driver: s7})
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Options{
		Program: "PROGRAM P\nVAR_EXTERNAL PV : DINT; Level : REAL; Running : BOOL; S7__Online : BOOL; Plant__Online : BOOL; END_VAR\nEND_PROGRAM",
		Driver:  m,
		Tags: []TagDef{
			Input("PV", Comms()), Input("Plant__Online", Comms()),
			Input("Level", Comms()), Input("Running", Comms()), Input("S7__Online", Comms()),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r, plant, s7
}

func readAny(t *testing.T, r *Runtime, name string) any {
	t.Helper()
	v, ok := r.Tags().ReadPath(name)
	if !ok {
		t.Fatalf("%s: no such tag", name)
	}
	return v
}

// #1502: one child that cannot read no longer freezes the others. The
// healthy child's values keep arriving and stay Good; the failed child's
// values hold their last reading, read Stale, and a BOOL among them that is
// no companion (Running) keeps its value, never an invented FALSE; its
// companion goes FALSE (a verdict, so not Stale); the read counts as
// failing for the input-read alarm; all of it clears on recovery.
func TestPartialReadDeliversTheHealthyChildren(t *testing.T) {
	r, plant, s7 := partialRig(t)
	r.Scan()
	if r.InputReadFailing() {
		t.Fatal("a whole read is not failing")
	}

	s7.setDown(true)
	plant.set("PV", int64(11))
	r.Scan()
	if got := readAny(t, r, "PV"); got != int64(11) {
		t.Errorf("PV = %v while s7 is down, want the healthy child's 11", got)
	}
	if got := readAny(t, r, "Level"); got != 5.0 {
		t.Errorf("Level = %v, want its last reading 5", got)
	}
	if got := readAny(t, r, "Running"); got != true {
		t.Errorf("Running = %v: a failed child's BOOL that is no companion keeps its last value", got)
	}
	if got := readAny(t, r, "S7__Online"); got != false {
		t.Errorf("S7__Online = %v while s7 cannot read, want FALSE", got)
	}
	if got := readAny(t, r, "Plant__Online"); got != true {
		t.Errorf("Plant__Online = %v, want the healthy child's TRUE", got)
	}
	q := r.Quality()
	for _, name := range []string{"Level", "Running"} {
		if q[name] != nio.Stale || r.TagQuality(name) != nio.Stale {
			t.Errorf("%s quality = %v / %v, want Stale (held)", name, q[name], r.TagQuality(name))
		}
	}
	for _, name := range []string{"PV", "Plant__Online", "S7__Online"} {
		if qq, said := q[name]; said || r.TagQuality(name) != nio.Good {
			t.Errorf("%s quality = %v (said %v) / %v, want Good", name, qq, said, r.TagQuality(name))
		}
	}
	if !r.InputReadFailing() {
		t.Error("a partial read must still count as failing (the input-read alarm)")
	}

	s7.setDown(false)
	s7.set("Level", 6.0)
	r.Scan()
	if got := readAny(t, r, "Level"); got != 6.0 {
		t.Errorf("Level = %v after recovery, want 6", got)
	}
	if got := readAny(t, r, "S7__Online"); got != true {
		t.Errorf("S7__Online = %v after recovery, want TRUE", got)
	}
	if q := r.Quality(); len(q) != 0 {
		t.Errorf("quality after recovery = %v, want all Good", q)
	}
	if r.InputReadFailing() {
		t.Error("the input read is whole again")
	}
}

// Every child of the set down: still a partial read, so each companion goes
// FALSE rather than freezing TRUE (the old whole-read failure).
func TestPartialReadEveryChildDown(t *testing.T) {
	r, plant, s7 := partialRig(t)
	r.Scan()
	plant.setDown(true)
	s7.setDown(true)
	r.Scan()
	for _, name := range []string{"Plant__Online", "S7__Online"} {
		if got := readAny(t, r, name); got != false {
			t.Errorf("%s = %v with every child down, want FALSE", name, got)
		}
	}
	if got := readAny(t, r, "PV"); got != int64(10) {
		t.Errorf("PV = %v, want its last reading", got)
	}
	if r.TagQuality("PV") != nio.Stale {
		t.Errorf("PV quality = %v, want Stale", r.TagQuality("PV"))
	}
	if !r.InputReadFailing() {
		t.Error("InputReadFailing = false with every child down")
	}
}

// Before any scan the read is failing (nothing read yet), as before #1502.
func TestInputReadFailingBeforeTheFirstScan(t *testing.T) {
	r, _, _ := partialRig(t)
	if !r.InputReadFailing() {
		t.Error("InputReadFailing = false before the first read")
	}
}

// A companion an OnlineTagger names, whatever its spelling, goes FALSE; a
// failed child's input that merely ends in __Online but is no BOOL input
// is held, never invented.
func TestPartialReadOnlineTaggerAndNonBoolCompanion(t *testing.T) {
	plant := &fakeChild{names: []string{"PV"}, vals: nio.Values{"PV": int64(1)}}
	site := &fakeChild{names: []string{"SiteUp", "Count__Online"}, vals: nio.Values{"SiteUp": true, "Count__Online": int64(3)}, online: []string{"SiteUp", "Count__Online"}}
	m, err := nio.NewMulti(nio.NamedDriver{Name: "plant", Driver: plant}, nio.NamedDriver{Name: "site", Driver: taggedChild{site}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Options{
		Program: "PROGRAM P\nVAR_EXTERNAL PV : DINT; SiteUp : BOOL; Count__Online : DINT; END_VAR\nEND_PROGRAM",
		Driver:  m,
		Tags:    []TagDef{Input("PV", Comms()), Input("SiteUp", Comms()), Input("Count__Online", Comms())},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	site.setDown(true)
	r.Scan()
	if got := readAny(t, r, "SiteUp"); got != false {
		t.Errorf("SiteUp (named by OnlineTags) = %v, want FALSE", got)
	}
	if got := readAny(t, r, "Count__Online"); got != int64(3) {
		t.Errorf("Count__Online, a DINT, = %v: no value is invented for a companion that is no BOOL", got)
	}
	if r.TagQuality("Count__Online") != nio.Stale {
		t.Errorf("Count__Online quality = %v, want Stale (held)", r.TagQuality("Count__Online"))
	}
}

// An instance whose members two children deliver: the failed child's
// member reads Stale and holds its value, the healthy child's member keeps
// arriving and stays Good, and an expr: over the failed member evaluates on
// the held value and reads Stale (§2.3: an expr takes the worst of its
// inputs).
func TestPartialReadInstanceMembersAndExpr(t *testing.T) {
	a := &fakeChild{names: []string{"T1.Level"}, vals: nio.Values{"T1.Level": 40.0}}
	b := &fakeChild{names: []string{"T1.Temp"}, vals: nio.Values{"T1.Temp": 20.0}}
	m, err := nio.NewMulti(nio.NamedDriver{Name: "a", Driver: a}, nio.NamedDriver{Name: "b", Driver: b})
	if err != nil {
		t.Fatal(err)
	}
	def := InstanceDef{Members: map[string]MemberDef{
		"Level": {Kind: MemberFrom},
		"Temp":  {Kind: MemberFrom},
		"Hot":   {Kind: MemberExpr, Expr: "Temp > 30.0"},
	}}
	r, err := New(Options{
		Program:   "PROGRAM P\nVAR_EXTERNAL T1 : Tank; END_VAR\nEND_PROGRAM",
		Libraries: []string{"TYPE Tank : STRUCT Level : REAL; Temp : REAL; Hot : BOOL; END_STRUCT; END_TYPE"},
		Driver:    m,
		Tags:      []TagDef{InstanceTag("T1", "Tank", def)},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	b.setDown(true)
	a.set("T1.Level", 41.0)
	r.Scan()
	r.Scan()
	if got := readAny(t, r, "T1.Level"); got != 41.0 {
		t.Errorf("T1.Level = %v, want the healthy child's 41", got)
	}
	if got := readAny(t, r, "T1.Temp"); got != 20.0 {
		t.Errorf("T1.Temp = %v, want its last reading 20", got)
	}
	if q := r.TagQuality("T1.Temp"); q != nio.Stale {
		t.Errorf("T1.Temp quality = %v, want Stale", q)
	}
	if q := r.TagQuality("T1.Level"); q != nio.Good {
		t.Errorf("T1.Level quality = %v, want Good", q)
	}
	if got := readAny(t, r, "T1.Hot"); got != false {
		t.Errorf("T1.Hot = %v, want the held Temp's FALSE", got)
	}
	q := r.Quality()
	if q["T1.Hot"] != nio.Stale || q["T1"] != nio.Stale {
		t.Errorf("Quality T1.Hot = %v, T1 = %v; want Stale for both (Temp is held)", q["T1.Hot"], q["T1"])
	}
}
