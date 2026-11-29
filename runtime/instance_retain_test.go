package runtime

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/retain"
)

// Memory members (struct wiring, #1458 slice 6; instance_retain.go,
// docs/design/one-struct-model.md §7): retained memory members are saved
// and loaded leaf by leaf, an instance never whole; set: seeds memory over
// the TYPE; a retained member with a literal initial value is a parameter.

const mtrLib = `
TYPE
  Lim : STRUCT
    Hi : REAL := 90.0;
    Lo : REAL;
  END_STRUCT;
  Mtr : STRUCT
    Running  : BOOL;
    SpeedSP  : REAL := 50.0;
    RunHours : REAL;
    Mode     : INT;
    Lim      : Lim;
    Start    : BOOL;
    Delay    : TIME := T#5s;
  END_STRUCT;
END_TYPE
`

func mtrDef(set map[string]any) InstanceDef {
	return InstanceDef{Members: map[string]MemberDef{
		"Running": {Kind: MemberFrom},
		"Start":   {Kind: MemberTo},
		"Mode":    {Kind: MemberMemory, Initial: true},
	}, Set: set}
}

func newMtr(t *testing.T, store retain.Store, set map[string]any, drv *pushDriver) *Runtime {
	t.Helper()
	o := Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL M1 : Mtr; END_VAR\nEND_PROGRAM",
		Libraries: []string{mtrLib},
		Tags:      []TagDef{InstanceTag("M1", "Mtr", mtrDef(set))},
		Retain:    store,
	}
	if drv != nil {
		o.Driver = drv
	}
	r, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mtrRead(t *testing.T, r *Runtime, path string) any {
	t.Helper()
	v, ok := r.Tags().ReadPath(path)
	if !ok {
		t.Fatalf("%s: no such member", path)
	}
	return v
}

func mtrWrite(t *testing.T, r *Runtime, path string, v any) {
	t.Helper()
	if errs := r.Tags().WriteAs([]WriteOp{{Path: path, Value: v}}, "user:op"); errs[0] != nil {
		t.Fatalf("write %s: %v", path, errs[0])
	}
}

// Only the retained memory leaves are saved, in their own section with
// their types; memory: initial, from: and to: members are not, and the
// instance is never under Tags.
func TestMemberRetainSavesOnlyRetainedMemory(t *testing.T) {
	r := newMtr(t, &fakeStore{}, nil, nil)
	mtrWrite(t, r, "M1.SpeedSP", 40.0)
	mtrWrite(t, r, "M1.Mode", 3)
	mtrWrite(t, r, "M1.Start", true)
	mtrWrite(t, r, "M1.Lim.Lo", 5.0)
	st := r.retainState()
	if _, ok := st.Tags["M1"]; ok {
		t.Errorf("the instance is saved whole under tags: %v", st.Tags["M1"])
	}
	got := st.Members["M1"]
	for _, p := range []string{"SpeedSP", "RunHours", "Lim.Hi", "Lim.Lo", "Delay"} {
		if _, ok := got[p]; !ok {
			t.Errorf("retained member %s is not saved (saved %v)", p, got)
		}
	}
	for _, p := range []string{"Mode", "Start", "Running"} {
		if _, ok := got[p]; ok {
			t.Errorf("%s is saved, but it is not retained memory", p)
		}
	}
	if m := got["SpeedSP"]; m.Type != "REAL" || m.Value != 40.0 {
		t.Errorf("SpeedSP saved as %+v, want REAL 40", m)
	}
	if m := got["Lim.Lo"]; m.Value != 5.0 {
		t.Errorf("Lim.Lo saved as %+v, want 5", m)
	}
}

// A load takes back only what is retained memory now: a hand-written
// command or reading, a member now memory: initial, a member that is gone
// and one whose type changed are each discarded and named; the instance's
// entry under Tags is never applied.
func TestMemberRetainLoadsOnlyRetainedMemory(t *testing.T) {
	store := &fakeStore{state: retain.State{
		Tags: map[string]any{"M1": map[string]any{"Start": true, "SpeedSP": 99.0, "Mode": 7}},
		Members: map[string]map[string]retain.Member{"M1": {
			"SpeedSP": {Type: "REAL", Value: 40.0},
			"Lim.Hi":  {Type: "REAL", Value: 85.0},
			"Lim.Lo":  {Type: "DINT", Value: 5},
			"Mode":    {Type: "INT", Value: 3},
			"Start":   {Type: "BOOL", Value: true},
			"Running": {Type: "BOOL", Value: true},
			"Gone":    {Type: "REAL", Value: 1.0},
		}, "Old": {"X": {Type: "REAL", Value: 1.0}}},
	}}
	r := newMtr(t, store, nil, nil)
	r.LoadRetained()
	want := map[string]any{"M1.SpeedSP": 40.0, "M1.Lim.Hi": 85.0, "M1.Lim.Lo": 0.0, "M1.Mode": int64(0), "M1.Start": false, "M1.Running": false}
	for p, w := range want {
		if got := mtrRead(t, r, p); !ParamValuesEqual(got, w) {
			t.Errorf("%s = %v after the load, want %v", p, got, w)
		}
	}
	disc := strings.Join(r.Stats().RetainDiscardedMembers, "\n")
	for _, w := range []string{
		"M1.Lim.Lo: its type changed from DINT to REAL",
		"M1.Mode: it is memory: initial now",
		"M1.Start: it is to now",
		"M1.Running: it is from now",
		"M1.Gone: type Mtr has no such member",
		"Old.X: the project has no instance Old",
	} {
		if !strings.Contains(disc, w) {
			t.Errorf("the discards do not say %q:\n%s", w, disc)
		}
	}
}

// A restore is not a write: a command the store holds by hand is not
// taken, and nothing the load restores puts a command in the push.
func TestMemberRetainRestoreIsNoCommand(t *testing.T) {
	store := &fakeStore{state: retain.State{Members: map[string]map[string]retain.Member{"M1": {
		"SpeedSP": {Type: "REAL", Value: 40.0},
		"Start":   {Type: "BOOL", Value: true},
	}}}}
	d := &pushDriver{}
	r := newMtr(t, store, nil, d)
	r.LoadRetained()
	r.Scan()
	r.Scan()
	for _, p := range d.pushes {
		if v, ok := p["M1.Start"]; ok {
			t.Fatalf("M1.Start was pushed (%v) after a restore; a restore is not a command", v)
		}
	}
	if got := mtrRead(t, r, "M1.SpeedSP"); got != 40.0 {
		t.Errorf("SpeedSP = %v, want the retained 40", got)
	}
	// The control: the same leaf, written, does go out.
	mtrWrite(t, r, "M1.Start", true)
	r.Scan()
	if v, ok := d.pushes[len(d.pushes)-1]["M1.Start"]; !ok || v != true {
		t.Fatalf("a written M1.Start was not pushed (pushes %v): the test above proves nothing", d.pushes)
	}
}

// set: seeds memory members over the TYPE's initial values; a retained
// value wins over it (Q4), and the parameter says the repo is ahead.
func TestMemberSetSeedsAndRetainedWins(t *testing.T) {
	r := newMtr(t, &fakeStore{}, map[string]any{"SpeedSP": 40.0, "Lim.Hi": 80.0, "Delay": "T#3s", "Mode": 2}, nil)
	for p, w := range map[string]any{"M1.SpeedSP": 40.0, "M1.Lim.Hi": 80.0, "M1.Mode": int64(2)} {
		if got := mtrRead(t, r, p); !ParamValuesEqual(got, w) {
			t.Errorf("%s = %v, want set:'s %v", p, got, w)
		}
	}
	if got := mtrRead(t, r, "M1.Delay"); !ParamValuesEqual(got, int64(3000)) {
		t.Errorf("Delay = %v, want set:'s T#3s", got)
	}

	// A redeploy changed set: SpeedSP from 50 (the base it was saved over)
	// to 40; the plant still holds the 50 the old one gave.
	store := &fakeStore{state: retain.State{
		Members:    map[string]map[string]retain.Member{"M1": {"SpeedSP": {Type: "REAL", Value: 50.0}}},
		ParamBases: map[string]any{"M1.SpeedSP": 50.0},
	}}
	r = newMtr(t, store, map[string]any{"SpeedSP": 40.0}, nil)
	r.LoadRetained()
	if got := mtrRead(t, r, "M1.SpeedSP"); got != 50.0 {
		t.Fatalf("SpeedSP = %v after the redeploy, want the retained 50 over set:'s 40", got)
	}
	p := param(t, r, "M1.SpeedSP")
	if p.State != ParamRepoAhead || p.Init != 40.0 || p.Value != 50.0 {
		t.Errorf("M1.SpeedSP: %+v, want repo-ahead, init 40, value 50", p)
	}
}

func TestMemberSetRefusesAMemberThatIsNotMemory(t *testing.T) {
	for _, set := range []map[string]any{{"Running": true}, {"Start": true}, {"Nope": 1}, {"SpeedSP": "fast"}} {
		_, err := New(Options{
			Program:   "PROGRAM Main\nVAR_EXTERNAL M1 : Mtr; END_VAR\nEND_PROGRAM",
			Libraries: []string{mtrLib},
			Tags:      []TagDef{InstanceTag("M1", "Mtr", mtrDef(set))},
		})
		if err == nil || !strings.Contains(err.Error(), "instance M1") {
			t.Errorf("set: %v: err %v, want a refusal naming the instance", set, err)
		}
	}
}

// A retained member with a literal initial value is a parameter by its
// path; one with none (a counter) is not; a type the tools do not pull or
// reset is still listed, marked manual. An outside write to it, by path or
// through the whole instance, is attributed.
func TestMemberParameters(t *testing.T) {
	r := newMtr(t, &fakeStore{}, map[string]any{"Lim.Lo": 10.0}, nil)
	names := map[string]Parameter{}
	for _, p := range r.Parameters() {
		names[p.Name] = p
	}
	for _, n := range []string{"M1.SpeedSP", "M1.Lim.Hi", "M1.Lim.Lo", "M1.Delay"} {
		if _, ok := names[n]; !ok {
			t.Errorf("%s is not a parameter (have %v)", n, names)
		}
	}
	for _, n := range []string{"M1.RunHours", "M1.Mode", "M1.Start", "M1.Running"} {
		if _, ok := names[n]; ok {
			t.Errorf("%s is a parameter; it has no literal initial value or is not retained memory", n)
		}
	}
	if names["M1.Delay"].Manual == "" || names["M1.SpeedSP"].Manual != "" {
		t.Errorf("manual: Delay %q, SpeedSP %q; want only the TIME marked", names["M1.Delay"].Manual, names["M1.SpeedSP"].Manual)
	}

	mtrWrite(t, r, "M1.SpeedSP", 42.0)
	if p := param(t, r, "M1.SpeedSP"); p.State != ParamPlantAhead || p.EditedBy != "user:op" {
		t.Errorf("after a write by path: %+v, want plant-ahead by user:op", p)
	}
	if errs := r.Tags().WriteAs([]WriteOp{{Path: "M1", Value: map[string]any{"Lim": map[string]any{"Hi": 70.0}}}}, "user:two"); errs[0] != nil {
		t.Fatal(errs[0])
	}
	if p := param(t, r, "M1.Lim.Hi"); p.State != ParamPlantAhead || p.EditedBy != "user:two" {
		t.Errorf("after a whole-instance write: %+v, want plant-ahead by user:two", p)
	}
	st := r.retainState()
	if st.ParamBases["M1.SpeedSP"] != 50.0 || st.ParamEdits["M1.SpeedSP"].By != "user:op" {
		t.Errorf("saved bases %v, edits %v: want M1.SpeedSP's base 50, edited by user:op", st.ParamBases, st.ParamEdits)
	}
}

// An import names two members of one instance: each is planned on what the
// one before it left, so both land, and each reports its own from and to.
func TestWriteSetTwoMembersOfOneInstance(t *testing.T) {
	r := newMtr(t, &fakeStore{}, nil, nil)
	out := r.Tags().WriteSet([]WriteOp{{Path: "M1.SpeedSP", Value: 45.0}, {Path: "M1.Lim.Hi", Value: 80.0}}, "user:op", false)
	for _, o := range out {
		if o.Err != nil {
			t.Fatal(o.Err)
		}
	}
	if out[0].From != 50.0 || out[0].To != 45.0 || out[1].From != 90.0 || out[1].To != 80.0 {
		t.Errorf("outcomes %+v", out)
	}
	if got := mtrRead(t, r, "M1.SpeedSP"); got != 45.0 {
		t.Errorf("SpeedSP = %v after the set, want 45: the second member's write undid the first", got)
	}
	if got := mtrRead(t, r, "M1.Lim.Hi"); got != 80.0 {
		t.Errorf("Lim.Hi = %v, want 80", got)
	}
}

// The saver writes the members section on its own, with no setpoint
// beside it.
func TestMemberRetainSaverTick(t *testing.T) {
	store := &fakeStore{}
	r := newMtr(t, store, nil, nil)
	r.Scan() // the first scan's takeover: a save before it is skipped
	mtrWrite(t, r, "M1.SpeedSP", 44.0)
	r.saveRetained(nil)
	store.mu.Lock()
	defer store.mu.Unlock()
	if m := store.state.Members["M1"]["SpeedSP"]; m.Value != 44.0 {
		t.Errorf("the store holds %+v, want SpeedSP 44", store.state.Members)
	}
}

// A member the program last changed is listed, attributed to the program,
// and never pending for the write-back (a counter is not tuning); one an
// operator changed is pending; a flat setpoint the program changed stays
// pending, as it ships (naut-lead, #1458 slice 6).
func TestMemberParametersTheProgramChangedAreNotWrittenBack(t *testing.T) {
	r, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL M1 : Mtr; SP : REAL; Go : BOOL; END_VAR\nIF Go THEN M1.SpeedSP := 61.0; M1.Lim.Hi := 70.0; SP := 9.0; END_IF;\nEND_PROGRAM",
		Libraries: []string{mtrLib},
		Tags:      []TagDef{InstanceTag("M1", "Mtr", mtrDef(nil)), Setpoint("SP", 5.0), State("Go", false)},
		Retain:    &fakeStore{},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	mtrWrite(t, r, "M1.Lim.Lo", 7.0) // an operator's (no literal init: not a parameter)
	mtrWrite(t, r, "M1.Lim.Hi", 85.0)
	mtrWrite(t, r, "Go", true)
	r.Scan() // the program: SpeedSP 61 (never touched from outside), Lim.Hi 70 (over the operator's 85), SP 9
	mtrWrite(t, r, "Go", false)
	mtrWrite(t, r, "M1.Delay", "T#2s") // an operator's, after the program
	pend := map[string]bool{}
	for _, p := range r.PendingParameters() {
		pend[p.Name] = true
	}
	for name, want := range map[string]struct {
		by      string
		pending bool
	}{
		"M1.SpeedSP": {"program", false},
		"M1.Lim.Hi":  {"program", false},
		"M1.Delay":   {"user:op", true},
		"SP":         {"", true},
	} {
		p := param(t, r, name)
		if p.State != ParamPlantAhead || p.EditedBy != want.by || pend[name] != want.pending {
			t.Errorf("%s: %+v, pending %v; want plant-ahead, editedBy %q, pending %v", name, p, pend[name], want.by, want.pending)
		}
	}
	if p := param(t, r, "M1.SpeedSP"); p.Instance != "M1" {
		t.Errorf("M1.SpeedSP's instance %q", p.Instance)
	}
}

// An enumeration member is saved with its members, so a redeploy that
// reorders them discards the value rather than reading the number anew; a
// number that is no member is discarded too. Through a real file store, a
// struct, an array of structs, a TIME, a STRING and an enumeration come back
// from JSON as they went.
func TestMemberRetainEnumAndJSON(t *testing.T) {
	lib := func(enum string) string {
		return "TYPE\n  Md : (" + enum + ");\n  Pt : STRUCT X : REAL; N : DINT; END_STRUCT;\n  Box : STRUCT\n    Mode : Md;\n    Pts : ARRAY[1..2] OF Pt;\n    Hold : TIME;\n    Tag : STRING;\n  END_STRUCT;\nEND_TYPE\n"
	}
	file := filepath.Join(t.TempDir(), "retain.json")
	run := func(enum string) *Runtime {
		r, err := New(Options{
			Program:   "PROGRAM Main\nVAR_EXTERNAL B1 : Box; END_VAR\nEND_PROGRAM",
			Libraries: []string{lib(enum)},
			Tags:      []TagDef{InstanceTag("B1", "Box", InstanceDef{})},
			Retain:    retain.New("", file),
		})
		if err != nil {
			t.Fatal(err)
		}
		r.LoadRetained()
		r.Scan()
		return r
	}
	r := run("Off, Hand, Auto")
	for p, v := range map[string]any{"B1.Mode": "Auto", "B1.Pts[2].X": 2.5, "B1.Pts[2].N": 7, "B1.Hold": "T#3s", "B1.Tag": "west"} {
		mtrWrite(t, r, p, v)
	}
	if _, err := r.saveRetainedErr(nil); err != nil {
		t.Fatal(err)
	}
	r = run("Off, Hand, Auto")
	for p, w := range map[string]any{"B1.Mode": "Auto", "B1.Pts[2].X": 2.5, "B1.Pts[2].N": int64(7), "B1.Hold": int64(3000), "B1.Tag": "west"} {
		if got := mtrRead(t, r, p); !ParamValuesEqual(got, w) && fmt.Sprint(got) != fmt.Sprint(w) {
			t.Errorf("%s = %v (%T) from the file, want %v", p, got, got, w)
		}
	}
	r = run("Off, Auto, Hand")
	if got := mtrRead(t, r, "B1.Mode"); got != "Off" {
		t.Errorf("Mode = %v after the enumeration was reordered, want its initial Off", got)
	}
	if d := strings.Join(r.Stats().RetainDiscardedMembers, "\n"); !strings.Contains(d, "B1.Mode: its type changed from Md(Off=0,Hand=1,Auto=2) to Md(Off=0,Auto=1,Hand=2)") {
		t.Errorf("discards: %s", d)
	}
	store := &fakeStore{state: retain.State{Members: map[string]map[string]retain.Member{"B1": {"Mode": {Type: "Md(Off=0,Hand=1,Auto=2)", Value: 7}}}}}
	r2, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL B1 : Box; END_VAR\nEND_PROGRAM",
		Libraries: []string{lib("Off, Hand, Auto")},
		Tags:      []TagDef{InstanceTag("B1", "Box", InstanceDef{})},
		Retain:    store,
	})
	if err != nil {
		t.Fatal(err)
	}
	r2.LoadRetained()
	if got := mtrRead(t, r2, "B1.Mode"); got != "Off" {
		t.Errorf("Mode = %v from a saved 7, want its initial Off: 7 is no member", got)
	}
}
