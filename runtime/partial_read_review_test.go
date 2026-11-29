package runtime

import (
	"errors"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
)

// loneDriver is one driver (no io.Multi) that answers a read with whatever
// the test says: a value map (nil allowed) and an error.
type loneDriver struct {
	names []string
	vals  nio.Values
	err   error
	q     map[string]nio.Quality // its Quality, when it reports one
}

func (d *loneDriver) ReadInputs() (nio.Values, error) { return d.vals, d.err }
func (d *loneDriver) WriteOutputs(nio.Values) error   { return nil }
func (d *loneDriver) InputNames() []string            { return d.names }
func (d *loneDriver) OutputNames() []string           { return nil }

type reportingLone struct{ *loneDriver }

func (d reportingLone) Quality() map[string]nio.Quality { return d.q }

// Fable on #1514: an instance's combined companion over a connection
// companion whose name nothing recognises (no OnlineTagger, no __Online
// suffix) goes FALSE once that companion is held: a held TRUE is the last
// reading, not news.
func TestPartialReadHeldConnectionCompanionDropsTheCombined(t *testing.T) {
	a := &fakeChild{names: []string{"T1.Level", "ConnA_Up"}, vals: nio.Values{"T1.Level": 1.0, "ConnA_Up": true}}
	b := &fakeChild{names: []string{"T1.Temp", "ConnB_Up"}, vals: nio.Values{"T1.Temp": 2.0, "ConnB_Up": true}}
	m, err := nio.NewMulti(nio.NamedDriver{Name: "a", Driver: a}, nio.NamedDriver{Name: "b", Driver: b})
	if err != nil {
		t.Fatal(err)
	}
	def := InstanceDef{
		Members:  map[string]MemberDef{"Level": {Kind: MemberFrom}, "Temp": {Kind: MemberFrom}},
		Online:   "T1__Online",
		OnlineOf: []string{"ConnA_Up", "ConnB_Up"},
	}
	r, err := New(Options{
		Program:   "PROGRAM P\nVAR_EXTERNAL T1 : Tank; ConnA_Up : BOOL; ConnB_Up : BOOL; T1__Online : BOOL; END_VAR\nEND_PROGRAM",
		Libraries: []string{"TYPE Tank : STRUCT Level : REAL; Temp : REAL; END_STRUCT; END_TYPE"},
		Driver:    m,
		Tags:      []TagDef{InstanceTag("T1", "Tank", def), Typed("ConnA_Up", RoleInput, "BOOL", Comms()), Typed("ConnB_Up", RoleInput, "BOOL", Comms()), Typed("T1__Online", RoleInput, "BOOL", Comms())},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	if !r.Tags().Bool("T1__Online") {
		t.Fatal("T1__Online should be TRUE with both connections up")
	}
	a.setDown(true)
	r.Scan()
	if r.Tags().Bool("T1__Online") {
		t.Error("T1__Online stays TRUE over a held ConnA_Up")
	}
	if got := readAny(t, r, "ConnA_Up"); got != true {
		t.Errorf("ConnA_Up = %v: an unrecognised companion is held, not rewritten", got)
	}
	a.setDown(false)
	r.Scan()
	if !r.Tags().Bool("T1__Online") {
		t.Error("T1__Online after recovery should be TRUE again")
	}
}

// A lone driver may return a PartialReadError too: a nil value map is no
// panic (its companion still goes FALSE), and one that holds nothing back
// is a whole failure (every input Stale), never a read that reads Good.
func TestPartialReadFromALoneDriver(t *testing.T) {
	d := &loneDriver{names: []string{"PV", "S7__Online"}, vals: nio.Values{"PV": int64(4), "S7__Online": true}}
	r, err := New(Options{
		Program: "PROGRAM P\nVAR_EXTERNAL PV : DINT; S7__Online : BOOL; END_VAR\nEND_PROGRAM",
		Driver:  d,
		Tags:    []TagDef{Input("PV", Comms()), Input("S7__Online", Comms())},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	d.vals, d.err = nil, nio.NewPartialReadError(errors.New("cpu gone"), []string{"PV", "S7__Online"}, []string{"S7__Online"})
	r.Scan()
	if r.Tags().Bool("S7__Online") {
		t.Error("S7__Online TRUE after a lone driver's partial read with no values")
	}
	if q := r.TagQuality("PV"); q != nio.Stale {
		t.Errorf("PV quality = %v, want Stale (held)", q)
	}

	d.vals, d.err = nio.Values{}, nio.NewPartialReadError(errors.New("vague"), nil, nil)
	r.Scan()
	if q := r.TagQuality("PV"); q != nio.Stale {
		t.Errorf("PV quality = %v after a partial read that held nothing back, want Stale (a whole failure)", q)
	}
	if !r.InputReadFailing() {
		t.Error("InputReadFailing = false")
	}
}

// A lone driver that reports no quality (so driverSaid's non-reporter
// branch) and holds an instance member: the member reads Stale.
func TestPartialReadLoneDriverInstanceMember(t *testing.T) {
	d := &loneDriver{names: []string{"T1.Level"}, vals: nio.Values{"T1.Level": 3.0}}
	r, err := New(Options{
		Program:   "PROGRAM P\nVAR_EXTERNAL T1 : Tank; END_VAR\nEND_PROGRAM",
		Libraries: []string{"TYPE Tank : STRUCT Level : REAL; Note : REAL; END_STRUCT; END_TYPE"},
		Driver:    d,
		Tags:      []TagDef{InstanceTag("T1", "Tank", InstanceDef{Members: map[string]MemberDef{"Level": {Kind: MemberFrom}}})},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	d.vals, d.err = nio.Values{}, nio.NewPartialReadError(errors.New("gone"), []string{"T1.Level"}, nil)
	r.Scan()
	if q := r.TagQuality("T1.Level"); q != nio.Stale {
		t.Errorf("T1.Level quality = %v, want Stale", q)
	}
}

// A held input the driver still calls Good reads Stale by TagQuality as by
// Quality.
func TestPartialReadHeldBeatsADriversGood(t *testing.T) {
	d := &loneDriver{names: []string{"Level", "Flow"}, vals: nio.Values{"Level": 1.0, "Flow": 2.0}, q: map[string]nio.Quality{"Level": nio.Good, "Flow": nio.Good}}
	r, err := New(Options{
		Program: "PROGRAM P\nVAR_EXTERNAL Level : REAL; Flow : REAL; END_VAR\nEND_PROGRAM",
		Driver:  reportingLone{d},
		Tags:    []TagDef{Input("Level", Comms()), Input("Flow", Comms())},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	d.vals, d.err = nio.Values{"Flow": 2.5}, nio.NewPartialReadError(errors.New("gone"), []string{"Level"}, nil)
	r.Scan()
	if q, tq := r.Quality()["Level"], r.TagQuality("Level"); q != nio.Stale || tq != nio.Stale {
		t.Errorf("Level quality = %v / TagQuality %v, want Stale for both", q, tq)
	}
	if tq := r.TagQuality("Flow"); tq != nio.Good {
		t.Errorf("Flow TagQuality = %v, want Good", tq)
	}
}

// Only a driver input is written FALSE: an OnlineTagger that names an
// instance's from: member leaves it held. A companion is found whatever
// the case of its suffix, and an input with no declared type is judged a
// BOOL by what the store holds.
func TestPartialReadWhichCompanionsGoFalse(t *testing.T) {
	site := &fakeChild{
		names:  []string{"T1.Up", "S7__ONLINE", "Loose__Online"},
		vals:   nio.Values{"T1.Up": true, "S7__ONLINE": true, "Loose__Online": true},
		online: nil,
	}
	plant := &fakeChild{names: []string{"PV"}, vals: nio.Values{"PV": int64(1)}}
	tagger := &fakeChild{names: []string{"T2.Up"}, vals: nio.Values{"T2.Up": true}, online: []string{"T2.Up"}}
	m, err := nio.NewMulti(nio.NamedDriver{Name: "site", Driver: site}, nio.NamedDriver{Name: "plant", Driver: plant}, nio.NamedDriver{Name: "tagger", Driver: taggedChild{tagger}})
	if err != nil {
		t.Fatal(err)
	}
	inst := func(name string) TagDef {
		return InstanceTag(name, "Box", InstanceDef{Members: map[string]MemberDef{"Up": {Kind: MemberFrom}}})
	}
	r, err := New(Options{
		Program:   "PROGRAM P\nVAR_EXTERNAL PV : DINT; S7__ONLINE : BOOL; T1 : Box; T2 : Box; END_VAR\nEND_PROGRAM",
		Libraries: []string{"TYPE Box : STRUCT Up : BOOL; END_STRUCT; END_TYPE"},
		Driver:    m,
		// Loose__Online: no type anywhere, so it is no seeded Comms input
		// and holds whatever its first delivery brought (a BOOL).
		Tags: []TagDef{Input("PV", Comms()), Input("S7__ONLINE", Comms()), Input("Loose__Online"), inst("T1"), inst("T2")},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	site.setDown(true)
	tagger.setDown(true)
	r.Scan()
	if got := readAny(t, r, "S7__ONLINE"); got != false {
		t.Errorf("S7__ONLINE = %v, want FALSE (the suffix in any case)", got)
	}
	if got := readAny(t, r, "Loose__Online"); got != false {
		t.Errorf("Loose__Online = %v, want FALSE (a BOOL by its stored value)", got)
	}
	for _, name := range []string{"T1.Up", "T2.Up"} {
		if got := readAny(t, r, name); got != true {
			t.Errorf("%s = %v: an instance member is no driver input, so it is held, never written FALSE", name, got)
		}
	}
}

// Scan after scan of one outage the held set is reused, not rebuilt.
func TestPartialReadReusesTheHeldSet(t *testing.T) {
	r, _, s7 := partialRig(t)
	r.Scan()
	s7.setDown(true)
	r.Scan()
	first := r.held.Load()
	r.Scan()
	if first == nil || r.held.Load() != first {
		t.Errorf("held set %p then %p, want the same one reused", first, r.held.Load())
	}
}

// Fable re-check on #1514: a failed child that owns no inputs (an
// output-only driver) holds nothing back, yet the healthy child's values
// keep arriving and stay Good: a partial read that delivered is taken at
// its word.
func TestPartialReadOutputOnlyChildDown(t *testing.T) {
	plant := &fakeChild{names: []string{"PV", "Plant__Online"}, vals: nio.Values{"PV": int64(10), "Plant__Online": true}}
	outs := &fakeChild{vals: nio.Values{}}
	m, err := nio.NewMulti(nio.NamedDriver{Name: "plant", Driver: plant}, nio.NamedDriver{Name: "outs", Driver: outs})
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Options{
		Program: "PROGRAM P\nVAR_EXTERNAL PV : DINT; Plant__Online : BOOL; END_VAR\nEND_PROGRAM",
		Driver:  m,
		Tags:    []TagDef{Input("PV", Comms()), Input("Plant__Online", Comms())},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	outs.setDown(true)
	plant.set("PV", int64(11))
	r.Scan()
	if got := readAny(t, r, "PV"); got != int64(11) {
		t.Errorf("PV = %v with an output-only child down, want the healthy child's 11", got)
	}
	if q := r.TagQuality("PV"); q != nio.Good {
		t.Errorf("PV quality = %v, want Good", q)
	}
	if !r.InputReadFailing() {
		t.Error("InputReadFailing = false while a child cannot read")
	}
}

// A held input its driver calls Substituted reads Stale by both paths: a
// substitute the driver applied stands for a value it did deliver.
func TestPartialReadHeldBeatsADriversSubstituted(t *testing.T) {
	d := &loneDriver{names: []string{"Level", "Flow"}, vals: nio.Values{"Level": 1.0, "Flow": 2.0}, q: map[string]nio.Quality{"Level": nio.Substituted}}
	r, err := New(Options{
		Program: "PROGRAM P\nVAR_EXTERNAL Level : REAL; Flow : REAL; END_VAR\nEND_PROGRAM",
		Driver:  reportingLone{d},
		Tags:    []TagDef{Input("Level", Comms()), Input("Flow", Comms())},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	d.vals, d.err = nio.Values{"Flow": 2.5}, nio.NewPartialReadError(errors.New("gone"), []string{"Level"}, nil)
	r.Scan()
	if q, tq := r.Quality()["Level"], r.TagQuality("Level"); q != nio.Stale || tq != nio.Stale {
		t.Errorf("Level quality = %v / TagQuality %v, want Stale for both", q, tq)
	}
}
