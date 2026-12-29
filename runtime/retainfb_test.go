package runtime

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// Block's counts every call: n and the inner block's n are VAR RETAIN, m
// is not.
const retainBlocks = `FUNCTION_BLOCK Leaf
VAR RETAIN n : DINT; END_VAR
VAR m : DINT; END_VAR
n := n + 1;
m := m + 1;
END_FUNCTION_BLOCK

FUNCTION_BLOCK Box
VAR inner : Leaf; loose : DINT; END_VAR
inner();
loose := loose + 1;
END_FUNCTION_BLOCK`

// No variable of the program is RETAIN.
const plainHolder = `PROGRAM Main
VAR a : Leaf; box : Box; arr : ARRAY[1..2] OF Leaf; END_VAR
a();
box();
arr[1]();
arr[2]();
arr[2]();
END_PROGRAM`

func blockRuntime(t *testing.T, main, lib string, store retain.Store) *Runtime {
	t.Helper()
	rt, err := New(Options{Program: main, Libraries: []string{lib}, Retain: store})
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

func localsJSON(t *testing.T, st retain.State) string {
	t.Helper()
	b, err := json.Marshal(st.Locals)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// viaJSON is st as the file store hands it back.
func viaJSON(t *testing.T, st retain.State) retain.State {
	t.Helper()
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var out retain.State
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// restart scans a new runtime once over st and answers its locals: a count
// kept reads one more than saved, one not kept reads one scan's.
func restart(t *testing.T, main, lib string, st retain.State) (map[string]any, *Runtime) {
	t.Helper()
	rt := blockRuntime(t, main, lib, &memStore{st: viaJSON(t, st)})
	rt.Scan()
	return rt.prog.Locals(), rt
}

func at(t *testing.T, v any, path string) any {
	t.Helper()
	for _, s := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[s]
		case []any:
			v = x[int(s[0]-'0')]
		default:
			t.Fatalf("%s: nothing at %q in %T", path, s, v)
		}
	}
	return v
}

func wantAt(t *testing.T, locals map[string]any, want map[string]int64) {
	t.Helper()
	for path, w := range want {
		if got := at(t, locals, path); !reflect.DeepEqual(got, w) {
			t.Errorf("%s = %v (%T), want %d", path, got, got, w)
		}
	}
}

// A block's VAR RETAIN is kept in an instance declared without RETAIN,
// nested and in arrays, and nothing else of the instance is.
func TestABlocksVarRetainIsKeptInAPlainInstance(t *testing.T) {
	rt := blockRuntime(t, plainHolder, retainBlocks, &memStore{})
	for range 3 {
		rt.Scan()
	}
	st := rt.retainState()
	want := `{"main":{"a":{"n":3},"arr":{"1":{"n":3},"2":{"n":6}},"box":{"inner":{"n":3}}}}`
	if got := localsJSON(t, st); got != want {
		t.Fatalf("saved %s, want %s", got, want)
	}
	locals, rt2 := restart(t, plainHolder, retainBlocks, st)
	// arr is a list, position 0 is subscript 1.
	wantAt(t, locals, map[string]int64{
		"a.n": 4, "a.m": 1, "box.inner.n": 4, "box.inner.m": 1, "box.loose": 1,
		"arr.0.n": 4, "arr.0.m": 1, "arr.1.n": 8, "arr.1.m": 2,
	})
	if got := rt2.Stats().RetainRefused; len(got) != 0 {
		t.Errorf("refused: %+v", got)
	}
}

// A file written before this: it holds what the program declared RETAIN and
// none of the blocks' members. It loads with nothing refused and the members
// start at their initial values.
func TestARetainFileWithoutBlockMembersLoads(t *testing.T) {
	const main = `PROGRAM Main
VAR RETAIN total : DINT; END_VAR
VAR a : Leaf; END_VAR
total := total + 1;
a();
END_PROGRAM`
	var st retain.State
	if err := json.Unmarshal([]byte(`{"locals":{"main":{"total":5}}}`), &st); err != nil {
		t.Fatal(err)
	}
	locals, rt := restart(t, main, retainBlocks, st)
	wantAt(t, locals, map[string]int64{"total": 6, "a.n": 1})
	if got := rt.Stats(); len(got.RetainRefused) != 0 {
		t.Errorf("refused %+v", got.RetainRefused)
	}
}

// Blocks with no VAR RETAIN add nothing to the file.
func TestBlocksWithoutVarRetainSaveNothing(t *testing.T) {
	lib := strings.ReplaceAll(retainBlocks, "VAR RETAIN", "VAR")
	rt := blockRuntime(t, plainHolder, lib, &memStore{})
	rt.Scan()
	if got := rt.retainState().Locals; got != nil {
		t.Errorf("saved %v, want nothing", got)
	}
}

// What the declarations say now is what comes back, whatever the file
// holds: an instance that was RETAIN whole, and a member no longer RETAIN.
func TestRestoreFollowsTheDeclarations(t *testing.T) {
	whole := strings.Replace(plainHolder, "VAR a : Leaf;", "VAR RETAIN a : Leaf; END_VAR VAR", 1)
	rt := blockRuntime(t, whole, retainBlocks, &memStore{})
	for range 3 {
		rt.Scan()
	}
	st := rt.retainState()
	if got := localsJSON(t, st); !strings.Contains(got, `"a":{"m":3,"n":3}`) {
		t.Fatalf("saved %s, want a whole", got)
	}
	locals, _ := restart(t, plainHolder, retainBlocks, st)
	wantAt(t, locals, map[string]int64{"a.n": 4, "a.m": 1})

	// The type loses one RETAIN member and gains another.
	swapped := strings.Replace(retainBlocks, "VAR RETAIN n : DINT; END_VAR\nVAR m : DINT; END_VAR",
		"VAR n : DINT; END_VAR\nVAR RETAIN m : DINT; END_VAR", 1)
	locals, _ = restart(t, plainHolder, swapped, st)
	wantAt(t, locals, map[string]int64{"a.n": 1, "a.m": 4, "box.inner.n": 1, "box.inner.m": 1})
}

// Array elements are matched by subscript and instances by name, so a
// change of bounds, a rename and a move never put a value somewhere else.
func TestRestoreNeverMovesABlocksMember(t *testing.T) {
	rt := blockRuntime(t, plainHolder, retainBlocks, &memStore{})
	for range 3 {
		rt.Scan()
	}
	st := rt.retainState()
	moved := strings.NewReplacer("ARRAY[1..2]", "ARRAY[0..1]", "arr[2]();\narr[2]();", "arr[0]();", "arr[2]", "arr[0]",
		"a : Leaf", "b : Leaf", "a();", "b();").Replace(plainHolder)
	locals, rt2 := restart(t, moved, retainBlocks, st)
	// arr[1] keeps its count at position 1; arr[0] is new, arr[2] is gone;
	// b is not a.
	wantAt(t, locals, map[string]int64{"arr.0.n": 1, "arr.1.n": 4, "b.n": 1, "box.inner.n": 4})
	var gone []string
	for _, r := range rt2.Stats().RetainRefused {
		gone = append(gone, r.Variable)
	}
	slices.Sort(gone)
	if !slices.Equal(gone, []string{"a", "arr[2]"}) {
		t.Errorf("reported gone %v, want a and arr[2]", gone)
	}
}

// An online edit: the members ride the edited program, and a restart reads
// them into the instances of the same names.
func TestABlocksVarRetainAcrossAnOnlineEdit(t *testing.T) {
	// The blocks in the program's own source, which an edit carries.
	source := retainBlocks + "\n" + plainHolder
	rt, err := New(Options{Program: source, Retain: &memStore{}})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		rt.Scan()
	}
	edited := strings.NewReplacer("a : Leaf", "b : Leaf", "a();", "b();").Replace(source)
	if _, err = rt.prog.SwapWarm(edited); err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	st := rt.retainState()
	want := `{"main":{"arr":{"1":{"n":4},"2":{"n":8}},"b":{"n":1},"box":{"inner":{"n":4}}}}`
	if got := localsJSON(t, st); got != want {
		t.Fatalf("saved %s, want %s", got, want)
	}
	// The same build starts again: the edit is replayed, then b is read.
	rt2, err := New(Options{Program: source, Retain: &memStore{st: viaJSON(t, st)}})
	if err != nil {
		t.Fatal(err)
	}
	rt2.Scan()
	wantAt(t, rt2.prog.Locals(), map[string]int64{"b.n": 2, "b.m": 1, "box.inner.n": 5, "arr.1.n": 10})
}

// A pair: the image's retain section carries the members of a program with
// no RETAIN variable of its own, as the saver writes them, and a takeover
// that loads that section has them.
func TestAPairCarriesABlocksVarRetain(t *testing.T) {
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	mod := func(o Options) Options { o.Libraries = []string{retainBlocks}; return o }
	lead, err := New(mod(hotOptions(clk, plainHolder, &memStore{}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	scanBoth(t, lead, clk, 3)
	raw, err := lead.ImageRetain(takeOne(t, lead, clk))
	if err != nil {
		t.Fatal(err)
	}
	var img retain.State
	if err := json.Unmarshal(raw, &img); err != nil {
		t.Fatal(err)
	}
	saved := localsJSON(t, viaJSON(t, lead.retainState()))
	if got := localsJSON(t, img); got != saved || !strings.Contains(got, `"box":{"inner":{"n":`) {
		t.Fatalf("image carries %s, the saver %s", got, saved)
	}
	n := at(t, lead.prog.Locals(), "box.inner.n").(int64)

	coord := &keepTerm{}
	stby, err := New(mod(hotOptions(clk, plainHolder, &memStore{st: retain.Carry(retain.State{}, img)}, coord)))
	if err != nil {
		t.Fatal(err)
	}
	coord.term.Store(4)
	coord.lead.Store(true)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		stby.Scan()
		if _, ok := stby.LeadingTerm(); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the standby never took over")
		}
	}
	stby.Scan()
	got := at(t, stby.prog.Locals(), "box.inner.n").(int64)
	if got <= n || got > n+2 {
		t.Errorf("box.inner.n %d after the takeover, want the leader's %d and the standby's own scans", got, n)
	}
}

// An array of blocks has no whole form: declared VAR RETAIN, or inside an
// instance that is, it keeps its blocks' RETAIN members.
func TestAnArrayOfBlocksUnderVarRetain(t *testing.T) {
	const lib = retainBlocks + `

FUNCTION_BLOCK Rack
VAR cards : ARRAY[1..2] OF Leaf; used : DINT; END_VAR
cards[2]();
used := used + 1;
END_FUNCTION_BLOCK`
	const main = `PROGRAM Main
VAR RETAIN arr : ARRAY[1..2] OF Leaf; rack : Rack; END_VAR
arr[1]();
rack();
END_PROGRAM`
	rt := blockRuntime(t, main, lib, &memStore{})
	for range 3 {
		rt.Scan()
	}
	st := rt.retainState()
	want := `{"main":{"arr":{"1":{"n":3},"2":{"n":0}},"rack":{"cards":{"1":{"n":0},"2":{"n":3}},"used":3}}}`
	if got := localsJSON(t, st); got != want {
		t.Fatalf("saved %s, want %s", got, want)
	}
	locals, _ := restart(t, main, lib, st)
	wantAt(t, locals, map[string]int64{"arr.0.n": 4, "arr.0.m": 1, "rack.cards.1.n": 4, "rack.cards.1.m": 1, "rack.used": 4})
}

// A VAR_IN_OUT array of blocks is the caller's: the callee saves nothing of
// it, declared VAR RETAIN or not.
func TestAnInOutArrayOfBlocksIsTheCallers(t *testing.T) {
	const lib = retainBlocks + `

FUNCTION_BLOCK User
VAR_IN_OUT cards : ARRAY[1..2] OF Leaf; END_VAR
VAR RETAIN used : DINT; END_VAR
cards[1]();
used := used + 1;
END_FUNCTION_BLOCK`
	const main = `PROGRAM Main
VAR arr : ARRAY[1..2] OF Leaf; plain : User; END_VAR
VAR RETAIN kept : User; END_VAR
plain(cards := arr);
kept(cards := arr);
END_PROGRAM`
	rt := blockRuntime(t, main, lib, &memStore{})
	for range 3 {
		rt.Scan()
	}
	st := rt.retainState()
	want := `{"main":{"arr":{"1":{"n":6},"2":{"n":0}},"kept":{"used":3},"plain":{"used":3}}}`
	if got := localsJSON(t, st); got != want {
		t.Fatalf("saved %s, want %s", got, want)
	}
	locals, rt2 := restart(t, main, lib, st)
	wantAt(t, locals, map[string]int64{"arr.0.n": 8, "kept.used": 4, "plain.used": 4})
	if got := rt2.Stats().RetainRefused; len(got) != 0 {
		t.Errorf("refused: %+v", got)
	}
}

const retainStructs = retainBlocks + `

TYPE
  Unit : STRUCT
    pump : Leaf;
    spare : ARRAY[1..2] OF Leaf;
    hours : DINT;
    wait : TON;
  END_STRUCT;
END_TYPE

// A block in a struct is stepped through a VAR_IN_OUT.
FUNCTION_BLOCK Run
VAR_IN_OUT b : Leaf; END_VAR
b();
END_FUNCTION_BLOCK

FUNCTION_BLOCK Skid
VAR u : Unit; used : DINT; step : Run; END_VAR
step(b := u.pump);
u.hours := u.hours + 1;
used := used + 1;
END_FUNCTION_BLOCK`

// A struct that holds blocks is kept like an instance: declared VAR RETAIN
// (or inside an instance that is) every member, otherwise only what the
// blocks in it declare VAR RETAIN.
func TestAStructHoldingBlocks(t *testing.T) {
	const main = `PROGRAM Main
VAR RETAIN kept : Unit; units : ARRAY[5..6] OF Unit; skid : Skid; END_VAR
VAR plain : Unit; step : Run; END_VAR
step(b := kept.pump);
step(b := kept.spare[2]);
kept.hours := kept.hours + 1;
step(b := units[6].pump);
units[6].hours := units[6].hours + 1;
skid();
step(b := plain.pump);
step(b := plain.spare[1]);
plain.hours := plain.hours + 1;
END_PROGRAM`
	rt := blockRuntime(t, main, retainStructs, &memStore{})
	for range 3 {
		rt.Scan()
	}
	st := rt.retainState()
	unit := func(n, hours int) string {
		return fmt.Sprintf(`{"hours":%d,"pump":{"m":%d,"n":%d},"spare":{"1":{"n":0},"2":{"n":0}}}`, hours, n, n)
	}
	want := `{"main":{"kept":{"hours":3,"pump":{"m":3,"n":3},"spare":{"1":{"n":0},"2":{"n":3}}},` +
		`"plain":{"pump":{"n":3},"spare":{"1":{"n":3},"2":{"n":0}}},` +
		`"skid":{"step":{},"u":` + unit(3, 3) + `,"used":3},` +
		`"units":{"5":` + unit(0, 0) + `,"6":` + unit(3, 3) + `}}}`
	if got := localsJSON(t, st); got != want {
		t.Fatalf("saved %s, want %s", got, want)
	}
	locals, rt2 := restart(t, main, retainStructs, st)
	wantAt(t, locals, map[string]int64{
		"kept.hours": 4, "kept.pump.n": 4, "kept.pump.m": 4, "kept.spare.1.n": 4, "kept.spare.1.m": 1,
		"units.1.hours": 4, "units.1.pump.n": 4, "units.1.pump.m": 4,
		"skid.used": 4, "skid.u.hours": 4, "skid.u.pump.m": 4,
		"plain.hours": 1, "plain.pump.n": 4, "plain.pump.m": 1, "plain.spare.0.n": 4,
	})
	if got := rt2.Stats().RetainRefused; len(got) != 0 {
		t.Errorf("refused: %+v", got)
	}
}

// A saved member that is not the mapping a struct holding blocks is kept as
// is refused, and the variable keeps its initial value.
func TestAStructHoldingBlocksRefusesAnotherShape(t *testing.T) {
	const main = `PROGRAM Main
VAR RETAIN kept : Unit; END_VAR
VAR step : Run; END_VAR
step(b := kept.pump);
END_PROGRAM`
	st := retain.State{Locals: map[string]map[string]any{"main": {"kept": 7}}}
	locals, rt := restart(t, main, retainStructs, st)
	wantAt(t, locals, map[string]int64{"kept.pump.n": 1})
	if got := rt.Stats().RetainRefused; len(got) != 1 {
		t.Errorf("refused: %+v, want one row", got)
	}
}

// The image a standby takes carries the blocks a struct holds as the saver
// writes them.
func TestAPairCarriesAStructHoldingBlocks(t *testing.T) {
	const main = `PROGRAM Main
VAR plain : Unit; step : Run; END_VAR
VAR RETAIN kept : Unit; units : ARRAY[5..6] OF Unit; END_VAR
step(b := plain.pump);
step(b := kept.pump);
step(b := units[6].pump);
kept.hours := kept.hours + 1;
END_PROGRAM`
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	o := hotOptions(clk, main, &memStore{}, nil)
	o.Libraries = []string{retainStructs}
	lead, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	scanBoth(t, lead, clk, 3)
	raw, err := lead.ImageRetain(takeOne(t, lead, clk))
	if err != nil {
		t.Fatal(err)
	}
	var img retain.State
	if err := json.Unmarshal(raw, &img); err != nil {
		t.Fatal(err)
	}
	saved := localsJSON(t, viaJSON(t, lead.retainState()))
	got := localsJSON(t, img)
	if got != saved || !strings.Contains(got, `"plain":{"pump":{"n":`) || !strings.Contains(got, `"kept":{"hours":`) {
		t.Fatalf("image carries %s, the saver %s", got, saved)
	}
}

// A VAR_IN_OUT struct holding blocks is the caller's: the callee saves
// nothing of it, declared VAR RETAIN or not.
func TestAnInOutStructHoldingBlocksIsTheCallers(t *testing.T) {
	const lib = retainStructs + `

FUNCTION_BLOCK User
VAR_IN_OUT u : Unit; us : ARRAY[1..2] OF Unit; END_VAR
VAR RETAIN used : DINT; END_VAR
VAR step : Run; END_VAR
step(b := u.pump);
step(b := us[1].pump);
used := used + 1;
END_FUNCTION_BLOCK`
	const main = `PROGRAM Main
VAR a : Unit; arr : ARRAY[1..2] OF Unit; plain : User; END_VAR
VAR RETAIN kept : User; END_VAR
plain(u := a, us := arr);
kept(u := a, us := arr);
END_PROGRAM`
	rt := blockRuntime(t, main, lib, &memStore{})
	for range 3 {
		rt.Scan()
	}
	got := localsJSON(t, rt.retainState())
	t.Log(got)
	for _, callee := range []string{`"kept":{`, `"plain":{`} {
		i := strings.Index(got, callee)
		if i < 0 {
			t.Fatalf("no %s in %s", callee, got)
		}
	}
	saved := rt.retainState().Locals["main"]
	for _, n := range []string{"kept", "plain"} {
		m := saved[n].(map[string]any)
		if m["u"] != nil || m["us"] != nil {
			t.Errorf("%s saved the caller's struct: %v", n, m)
		}
	}
}

// A retained global instance keeps the blocks its struct holds too.
func TestAGlobalInstanceWithAStructHoldingBlocks(t *testing.T) {
	const lib = `TYPE Tally : STRUCT c : CTU; hours : DINT; END_STRUCT; END_TYPE

FUNCTION_BLOCK Up
VAR_IN_OUT c : CTU; END_VAR
c(CU := TRUE, PV := 100);
c(CU := FALSE, PV := 100);
END_FUNCTION_BLOCK

FUNCTION_BLOCK Meter
VAR u : Tally; step : Up; END_VAR
step(c := u.c);
u.hours := u.hours + 1;
END_FUNCTION_BLOCK`
	const main = `PROGRAM Main
VAR_EXTERNAL g : Meter; END_VAR
g();
END_PROGRAM`
	start := func(store retain.Store) *Runtime {
		rt, err := New(Options{
			Program: main, Libraries: []string{lib}, Retain: store,
			Tags: []TagDef{{Name: "g", Role: RoleState, Type: "Meter", Retain: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}
	store := &memStore{}
	rt := start(store)
	for range 3 {
		rt.Scan()
	}
	if _, err := rt.saveRetainedErr(nil); err != nil {
		t.Fatal(err)
	}
	rt2 := start(&memStore{st: viaJSON(t, store.st)})
	rt2.Scan()
	for path, want := range map[string]string{"u.hours": "4", "u.c.CV": "4"} {
		if got := fmt.Sprint(instPath(t, rt2, "g", path)); got != want {
			t.Errorf("g.%s = %s, want %s", path, got, want)
		}
	}
	if got := rt2.Stats().RetainRefused; len(got) != 0 {
		t.Errorf("refused: %+v", got)
	}
}

// instPath is a member of a global instance, by dotted name.
func instPath(t *testing.T, rt *Runtime, tag, path string) any {
	t.Helper()
	v, err := rt.Tags().ReadGlobal(tag)
	if err != nil {
		t.Fatal(err)
	}
next:
	for _, name := range strings.Split(path, ".") {
		if v.Kind == ir.TypeFB {
			for i, s := range v.FB.Def.AllSlots() {
				if s.Name == name {
					v = v.FB.Slots[i]
					continue next
				}
			}
		} else if v.Kind == ir.TypeStruct {
			for i, f := range v.Struct.Fields {
				if f.Name == name {
					v = v.Fld[i]
					continue next
				}
			}
		}
		t.Fatalf("%s.%s: no %s", tag, path, name)
	}
	return v.I
}

// A saved member of a struct, or a subscript of an array, that is no longer
// there is listed as gone wherever the restore passes over it in silence. A
// plain struct kept whole is refused as a whole instead, and not listed too.
func TestAStructsGoneMembersAreListed(t *testing.T) {
	const lib = retainStructs + `

TYPE Flat : STRUCT hours : DINT; END_STRUCT; END_TYPE

FUNCTION_BLOCK Holder
VAR f : Flat; END_VAR
END_FUNCTION_BLOCK`
	const main = `PROGRAM Main
VAR RETAIN kept : Unit; units : ARRAY[5..6] OF Unit; cards : ARRAY[1..2] OF Leaf; flat : Flat; END_VAR
VAR plain : Unit; stripped : Flat; holder : Holder; END_VAR
END_PROGRAM`
	old := map[string]any{"n": 5}
	st := retain.State{Locals: map[string]map[string]any{"main": {
		"kept":     map[string]any{"hours": 3, "old": old, "spare": map[string]any{"3": old}},
		"plain":    map[string]any{"old": old},
		"units":    map[string]any{"5": map[string]any{"old": old}, "9": map[string]any{"pump": old}},
		"cards":    map[string]any{"3": old},
		"stripped": map[string]any{"old": old},
		"holder":   map[string]any{"f": map[string]any{"old": old}},
		"flat":     map[string]any{"hours": 1, "old": 1},
	}}}
	_, rt := restart(t, main, lib, st)
	var gone, other []string
	for _, row := range rt.Stats().RetainRefused {
		if row.Kind == RetainRefusedGone {
			gone = append(gone, row.Variable)
		} else {
			other = append(other, row.Variable)
		}
	}
	slices.Sort(gone)
	want := []string{"cards[3]", "holder.f.old", "kept.old", "kept.spare[3]", "plain.old", "stripped.old", "units[5].old", "units[9]"}
	if !slices.Equal(gone, want) {
		t.Errorf("gone %v, want %v", gone, want)
	}
	if !slices.Equal(other, []string{"flat"}) {
		t.Errorf("refused %v, want flat alone", other)
	}
}
