package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// #2148: a retained tag whose saved value is of another kind than its
// declared type got that value anyway, with no error, and the next save
// wrote it back.

// logTo sends rt's log to a buffer.
func logTo(rt *Runtime) *bytes.Buffer {
	var b bytes.Buffer
	rt.log = slog.New(slog.NewTextHandler(&b, nil))
	return &b
}

// Every elementary type against every shape a saved value can have, for a
// tag and a VAR RETAIN local. "" is refused: the initial value stays, one
// warning says so, and the load counts one error (one per load, not value).
func TestRetainedValueOfAnotherKindIsRefused(t *testing.T) {
	saved := []string{`"12"`, `"T#3s"`, `true`, `12`, `12.5`, `[1]`, `{"a":1}`}
	for typ, c := range map[string]struct {
		init any
		seed string
		want []string
	}{
		"REAL":   {5.5, "5.5", []string{"", "", "", "12", "12.5", "", ""}},
		"DINT":   {5, "5", []string{"", "", "", "12", "", "", ""}},
		"BOOL":   {true, "true", []string{"", "", "true", "", "", "", ""}},
		"STRING": {"s", `"s"`, []string{`"12"`, `"T#3s"`, "", "", "", "", ""}},
		"TIME":   {"T#5s", "5000", []string{"", "3000", "", "12", "", "", ""}},
		"Mode":   {"Run", "10", []string{"", "", "", "12", "", "", ""}},
	} {
		for i, raw := range saved {
			t.Run(typ+"/"+raw, func(t *testing.T) {
				var v any
				if err := json.Unmarshal([]byte(raw), &v); err != nil {
					t.Fatal(err)
				}
				lit := fmt.Sprint(c.init)
				if typ == "STRING" {
					lit = "'s'"
				}
				store := &fakeStore{state: retain.State{
					Tags:   map[string]any{"S": v, "Other": 7.5},
					Locals: map[string]map[string]any{MainTaskName: {"K": v, "L": 8.5}},
				}}
				rt, err := New(Options{
					Libraries: []string{"TYPE Mode : (Idle, Run := 10, Fault) := Idle; END_TYPE\n"},
					Program: "PROGRAM P\nVAR_EXTERNAL S : " + typ + "; Other : REAL; END_VAR\n" +
						"VAR RETAIN K : " + typ + " := " + lit + "; L : REAL; END_VAR\nEND_PROGRAM\n",
					Tags:   []TagDef{Typed("S", RoleSetpoint, typ, Init(c.init)), Setpoint("Other", 1.0)},
					Retain: store,
				})
				if err != nil {
					t.Fatal(err)
				}
				log := logTo(rt)
				rt.Scan()

				want, bad := c.want[i], c.want[i] == ""
				if bad {
					want = c.seed
				}
				tag, err := rt.Tags().ReadGlobal("S")
				if err != nil {
					t.Fatal(err)
				}
				locals := rt.prog.RetainedLocals()
				for what, got := range map[string]any{"tag": plainNumeric(tag), "local": locals["K"]} {
					if b, _ := json.Marshal(got); string(b) != want {
						t.Errorf("%s: %s, want %s", what, b, want)
					}
				}
				if declared := rt.Tags().TypeOf("S"); tag.Kind != declared.Kind {
					t.Errorf("the tag holds a %s, declared %s", tag.Kind, declared)
				}
				// What was saved beside it is back.
				if rt.Tags().Real("Other") != 7.5 || locals["L"] != 8.5 {
					t.Errorf("Other %v, L %v: want 7.5 and 8.5", rt.Tags().Real("Other"), locals["L"])
				}
				n := 0
				if bad {
					n = 2 // the tags' load and the locals'
				}
				if got := rt.Stats().RetainErrors; got != uint64(n) {
					t.Errorf("retainErrors %d, want %d (%s)", got, n, rt.Stats().LastRetainError)
				}
				if got := strings.Count(log.String(), "level=WARN"); got != n {
					t.Errorf("%d warnings, want %d:\n%s", got, n, log)
				}
				if bad && (!strings.Contains(log.String(), "tag=S ") || !strings.Contains(log.String(), "variable=K task=main") ||
					!strings.Contains(log.String(), "type="+typ+" saved=")) {
					t.Errorf("the warnings do not name the tag, the variable and the type:\n%s", log)
				}

				// The next save holds what the controller runs on, so the
				// next start has nothing to refuse.
				save(t, rt)
				if b, _ := json.Marshal(store.state.Tags["S"]); string(b) != want {
					t.Errorf("saved %s, want %s", b, want)
				}
			})
		}
	}
}

// A null is not a value: a REAL that was NaN is saved as one, so it is no
// error and no warning, or it would come back at every restart.
func TestRetainedNullIsQuiet(t *testing.T) {
	for typ, init := range map[string]any{"REAL": 5.5, "DINT": 5, "BOOL": true, "STRING": "s", "TIME": "T#5s"} {
		rt, err := New(Options{
			Program: "PROGRAM P\nVAR_EXTERNAL S : " + typ + "; END_VAR\nEND_PROGRAM\n",
			Tags:    []TagDef{Typed("S", RoleSetpoint, typ, Init(init))},
			Retain:  &fakeStore{state: retain.State{Tags: map[string]any{"S": nil}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		seed, _ := rt.Tags().ReadGlobal("S")
		log := logTo(rt)
		rt.Scan()
		if got, _ := rt.Tags().ReadGlobal("S"); got.Kind != seed.Kind || plain(got) != plain(seed) || rt.Stats().RetainErrors != 0 || log.Len() != 0 {
			t.Errorf("%s: %v (want %v), %d errors, log %q", typ, plain(got), plain(seed), rt.Stats().RetainErrors, log)
		}
	}
}

// A struct saved with a NaN member gets its other members back: only the
// null one keeps its initial value, at any depth, in a tag and in a local.
// Saved by the runtime itself, so the test holds the form a save gives it.
func TestRetainedStructWithANaNMember(t *testing.T) {
	const typ = "ARRAY[1..2] OF Rec"
	store := &fakeStore{}
	start := func() *Runtime {
		t.Helper()
		rt, err := New(Options{
			Libraries: []string{"TYPE Pt : STRUCT X : REAL := 1.5; Y : REAL; END_STRUCT;\n" +
				"Rec : STRUCT A : REAL := 2.5; N : DINT; P : Pt; L : ARRAY[0..1] OF REAL; END_STRUCT; END_TYPE\n"},
			Program: "PROGRAM P\nVAR_EXTERNAL R : Rec; Rs : " + typ + "; END_VAR\nVAR RETAIN K : Rec; END_VAR\nEND_PROGRAM\n",
			Tags:    []TagDef{Typed("R", RoleSetpoint, "Rec"), Typed("Rs", RoleSetpoint, typ)},
			Retain:  store,
		})
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}
	rt := start()
	logTo(rt)
	rt.Scan()
	nan := math.NaN()
	pt := map[string]any{"X": nan, "Y": 4.0}
	rec := map[string]any{"A": nan, "N": int64(7), "P": pt, "L": []any{nan, 6.0}}
	for path, v := range map[string]any{"R": rec, "Rs[2]": rec} {
		if err := rt.Tags().SetPath(path, v); err != nil {
			t.Fatal(err)
		}
	}
	r, _ := rt.Tags().ReadGlobal("R")
	for i, s := range rt.prog.prog.Slots {
		if ir.SameName(s.Name, "K") {
			rt.prog.frame.Slots[i] = ir.CloneValue(r)
		}
	}
	save(t, rt)
	raw, err := json.Marshal(store.state) // through JSON, as a store keeps it
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), `"A":null`); n != 3 {
		t.Fatalf("%d saved nulls for A, want 3 (R, Rs[2], K): %s", n, raw)
	}
	store.state = retain.State{}
	if err := json.Unmarshal(raw, &store.state); err != nil {
		t.Fatal(err)
	}

	rt = start()
	log := logTo(rt)
	rt.Scan()
	const want = `{"A":2.5,"L":[0,6],"N":7,"P":{"X":1.5,"Y":4}}`
	r, _ = rt.Tags().ReadGlobal("R")
	rs, _ := rt.Tags().ReadGlobal("Rs")
	for what, v := range map[string]any{"R": plain(r), "Rs[2]": plain(rs.Arr[1]), "K": rt.prog.RetainedLocals()["K"]} {
		if b, _ := json.Marshal(v); string(b) != want {
			t.Errorf("%s = %s, want %s", what, b, want)
		}
	}
	if rt.Stats().RetainErrors != 0 || log.Len() != 0 {
		t.Errorf("%d errors (%s), log %q; a NaN is no error", rt.Stats().RetainErrors, rt.Stats().LastRetainError, log)
	}
}

// A null member that is not a REAL is no NaN: no save writes one, so the
// store was edited. It is left out the same way, with one warning, and is no
// retain error. A REAL one beside it stays quiet.
func TestRetainedNullMemberOfAnotherTypeWarns(t *testing.T) {
	rec := map[string]any{"A": nil, "N": nil, "B": 4.0, "In": []any{map[string]any{"S": nil, "X": 3.0}}}
	store := &fakeStore{state: retain.State{
		Tags:   map[string]any{"R": rec},
		Locals: map[string]map[string]any{MainTaskName: {"K": rec}},
	}}
	rt, err := New(Options{
		Libraries: []string{"TYPE Pt : STRUCT S : STRING; X : REAL; END_STRUCT;\n" +
			"Rec : STRUCT A : REAL := 2.5; N : DINT := 5; B : REAL; In : ARRAY[3..3] OF Pt; END_STRUCT; END_TYPE\n"},
		Program: "PROGRAM P\nVAR_EXTERNAL R : Rec; END_VAR\nVAR RETAIN K : Rec; END_VAR\nEND_PROGRAM\n",
		Tags:    []TagDef{Typed("R", RoleSetpoint, "Rec")},
		Retain:  store,
	})
	if err != nil {
		t.Fatal(err)
	}
	log := logTo(rt)
	rt.Scan()
	const want = `{"A":2.5,"B":4,"In":[{"S":"","X":3}],"N":5}`
	r, _ := rt.Tags().ReadGlobal("R")
	for what, v := range map[string]any{"R": plain(r), "K": rt.prog.RetainedLocals()["K"]} {
		if b, _ := json.Marshal(v); string(b) != want {
			t.Errorf("%s = %s, want %s", what, b, want)
		}
	}
	for _, line := range []string{"tag=R.N type=", "tag=R.In[3].S type=", "variable=K.N task=main ", "variable=K.In[3].S task=main "} {
		if strings.Count(log.String(), line) != 1 {
			t.Errorf("no one warning with %q", line)
		}
	}
	if n := strings.Count(log.String(), "level="); n != 4 || rt.Stats().RetainErrors != 0 {
		t.Errorf("%d log lines and %d retain errors, want 4 and 0:\n%s", n, rt.Stats().RetainErrors, log)
	}
	save(t, rt)
	if b, _ := json.Marshal(store.state.Tags["R"]); string(b) != want {
		t.Errorf("saved %s, want %s", b, want)
	}
}

// A tag retained by name alone (Options.RetainTags) has no type to hold a
// value to: it comes back as it was saved, as before.
func TestRetainedTagWithNoDeclaration(t *testing.T) {
	rt, err := New(Options{
		Program:    "PROGRAM P\nEND_PROGRAM\n",
		RetainTags: []string{"Free", "Shape"},
		Retain:     &fakeStore{state: retain.State{Tags: map[string]any{"Free": "x", "Shape": []any{1.0}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	logTo(rt)
	rt.Scan()
	if v, err := rt.Tags().ReadGlobal("Free"); err != nil || v.S != "x" {
		t.Errorf("Free = %v, %v", v, err)
	}
	if _, err := rt.Tags().ReadGlobal("Shape"); err == nil || !strings.Contains(rt.Stats().LastRetainError, "Shape") {
		t.Errorf("Shape: %v; a list made a tag, or nothing said it did not (%q)", err, rt.Stats().LastRetainError)
	}
}

// The issue's repro over the file store: a setpoint's type changes between
// two versions of a project. Every refused tag is named, by the start that
// refused it only, and the message does not claim the store was unreadable.
func TestRetypedSetpointsAcrossVersions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retain.json")
	start := func(typ string, a, b any) (*Runtime, string) {
		t.Helper()
		var def bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&def, nil)))
		defer slog.SetDefault(prev)
		rt, err := New(Options{
			Program: "PROGRAM P\nVAR_EXTERNAL A, B : " + typ + "; Keep, Out : REAL; END_VAR\nEND_PROGRAM\n",
			Tags: []TagDef{Typed("A", RoleSetpoint, typ, Init(a)), Typed("B", RoleSetpoint, typ, Init(b)),
				Setpoint("Keep", 1.0), Typed("Out", RoleOutput, "REAL")},
			Retain: retain.New("unused", path),
		})
		if err != nil {
			t.Fatal(err)
		}
		rt.LoadRetained()
		rt.Scan()
		return rt, def.String()
	}
	rt, _ := start("STRING", "12", strings.Repeat("y", 200))
	rt.Tags().Set("Keep", 42.0)
	save(t, rt)

	rt, log := start("REAL", 5.0, 6.0)
	if a, b, k := rt.Tags().Real("A"), rt.Tags().Real("B"), rt.Tags().Real("Keep"); a != 5 || b != 6 || k != 42 {
		t.Fatalf("A %v B %v Keep %v; want the seeds 5 and 6, and the kept 42", a, b, k)
	}
	st := rt.Stats()
	if st.RetainErrors != 1 || !strings.Contains(st.LastRetainError, "tag A: want REAL") || !strings.Contains(st.LastRetainError, "tag B: want REAL") {
		t.Errorf("%d retain errors, last %q; want one that names A and B", st.RetainErrors, st.LastRetainError)
	}
	if strings.Count(log, "level=WARN") != 2 || strings.Contains(log, "level=ERROR") || strings.Contains(log, "could not be loaded") ||
		!strings.Contains(log, `saved="\"12\"" keeps=5 refused=2`) || strings.Contains(log, strings.Repeat("y", 81)) {
		t.Errorf("want one warning per tag, with what was saved (cut short), and no word of an unreadable store:\n%s", log)
	}
	save(t, rt)
	if rt, log = start("REAL", 5.0, 6.0); rt.Stats().RetainErrors != 0 || log != "" {
		t.Errorf("the start after: %q, log %q; want nothing left to refuse", rt.Stats().LastRetainError, log)
	}
}

// A tag a Go write left holding another kind takes the saved value by its
// declared type, not by what it happens to hold.
func TestRetainedValueFitsTheDeclaredType(t *testing.T) {
	store := &fakeStore{state: retain.State{Tags: map[string]any{"S": 12.0}}}
	rt, err := New(Options{
		Program: "PROGRAM P\nVAR_EXTERNAL S : DINT; END_VAR\nEND_PROGRAM\n",
		Tags:    []TagDef{Typed("S", RoleSetpoint, "DINT", Init(5))},
		Retain:  store,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Tags().Set("S", "text")
	rt.Scan()
	if v, _ := rt.Tags().ReadGlobal("S"); v.Kind != ir.TypeInt || v.I != 12 {
		t.Errorf("S = %v (%s), want the DINT 12", plain(v), v.Kind)
	}
}

// A global block instance's variable that does not fit is logged as well,
// once per start: LoadRetained and the takeover both restore it.
func TestRefusedInstanceVariableIsLoggedOnce(t *testing.T) {
	rt, err := New(Options{
		Program: "FUNCTION_BLOCK Meter VAR Total : REAL := 1.5; N : DINT; END_VAR N := N; END_FUNCTION_BLOCK\n" +
			"PROGRAM P\nVAR_EXTERNAL M : Meter; END_VAR\nM();\nEND_PROGRAM\n",
		Tags:   []TagDef{{Name: "M", Role: RoleState, Type: "Meter", Retain: true}},
		Retain: &fakeStore{state: retain.State{Tags: map[string]any{"M": map[string]any{"Total": "x", "N": 4.0}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	log := logTo(rt)
	rt.LoadRetained()
	rt.Scan()
	if strings.Count(log.String(), "level=WARN") != 1 || !strings.Contains(log.String(), "tag=M.Total ") {
		t.Errorf("want one warning naming M.Total:\n%s", log)
	}
	if got := rt.Stats().RetainErrors; got != 1 {
		t.Errorf("retainErrors %d, want 1", got)
	}
}

// heldAlarms is a pair's alarm retainer that holds what the last restore
// gave it, as the engine does.
type heldAlarms struct {
	recPairAlarms
	held map[string]retain.AlarmRetain
}

func (h *heldAlarms) RestoreAlarmsSynced(m map[string]retain.AlarmRetain, synced bool) {
	h.held = m
	h.recPairAlarms.RestoreAlarmsSynced(m, synced)
}

// On a pair one refused tag costs no alarm its acknowledgement: only an
// unreadable store restores the alarms a second time, from the log alone.
// __Substitute_Fault is raised all the same, since the logic runs on
// another value than the one that was kept, until a load has none.
func TestPairTakeoverWithARefusedTagKeepsTheAlarms(t *testing.T) {
	coord := lead(false)
	store := &fakeStore{state: retain.State{
		Tags:   map[string]any{"SP": "text", "Keep": 7.5},
		Alarms: map[string]retain.AlarmRetain{"HighLevel": {Acked: true}},
	}}
	clk := noon()
	rt, err := New(Options{
		Program: expiryProgram, Clock: clk, Coordinator: coord, Retain: store,
		Driver: &hookDriver{fieldDriver: &fieldDriver{in: nio.Values{"Level": 10.0, "Flow": 3.0}}},
		Tags: []TagDef{
			Input("Level"), Input("Flow"), Setpoint("SP", 1.0), Setpoint("Keep", 1.0),
			State("SawFlag", false), State("SawExpired", false), State("Permit", false), State("Mirror", 0.0),
		},
		Substitutable: []string{"Level", "Flow"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.mono = clk.monoNow
	al := &heldAlarms{}
	rt.SetAlarms(al)
	rt.SetIntentLog(&fakeLog{}, time.Second)
	events := collect(rt)
	rt.Scan() // standby
	coord.set(true)
	scanUntilLogic(t, rt)
	if got := al.got(); len(got) != 1 || !got[0] || !al.held["HighLevel"].Acked {
		t.Errorf("restores %v, held %+v; want one, with the saved acknowledgement", got, al.held)
	}
	if sp, keep := rt.Tags().Real("SP"), rt.Tags().Real("Keep"); sp != 1 || keep != 7.5 {
		t.Errorf("SP %v, Keep %v; want the seed 1 and the kept 7.5", sp, keep)
	}
	evs := events()
	if !rt.Tags().Bool(SubstituteFaultTag) || !hasEvent(evs, SubstituteEventFault, SubstituteReasonRetainValueRefused) ||
		hasEvent(evs, SubstituteEventFault, SubstituteReasonRetainLoadFailed) {
		t.Errorf("events %+v; want __Substitute_Fault raised for a refused value, not for a failed load", evs)
	}
	if rt.RetainLoadFailed() {
		t.Error("the takeover counts the store as unreadable")
	}
	save(t, rt)
	coord.set(false)
	rt.Scan()
	coord.set(true)
	scanUntilLogic(t, rt)
	if rt.Tags().Bool(SubstituteFaultTag) {
		t.Error("__Substitute_Fault is still true after a load with nothing refused")
	}
	if evs := events(); !hasEvent(evs, SubstituteEventFaultClear, SubstituteReasonRetainValueRefused) {
		t.Errorf("events %+v; want the fault's clearing", evs)
	}
}
