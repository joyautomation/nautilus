package runtime

import (
	"errors"
	"fmt"
	"reflect"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// #1936: a client's write that lands while a scan runs was answered "done"
// and then overwritten by that scan's commit, when the program assigns the
// tag. The rule these tests hold the runtime to: an outside write that
// lands mid-scan leaves the store, and gives the driver, exactly what the
// same write would have just after that scan. So each case runs twice, as
// "scan, then write" and as "write during the scan", and compares.

const outsideLib = mergeLib + `
TYPE
  Mode : (Off, Run := 3, Clean := 7);
  Moded : STRUCT
    M : Mode;
    N : DINT;
  END_STRUCT;
END_TYPE
`

// traceDriver keeps every push it takes; fail, when set, refuses one.
type traceDriver struct {
	mu     sync.Mutex
	pushes []nio.Values
	fail   bool
}

func (d *traceDriver) ReadInputs() (nio.Values, error) { return nio.Values{}, nil }
func (d *traceDriver) WriteOutputs(v nio.Values) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fail {
		d.fail = false
		return errors.New("refused")
	}
	c := nio.Values{}
	for k, x := range v {
		if iv, ok := x.(ir.Value); ok {
			x = plain(iv)
		}
		c[k] = x
	}
	d.pushes = append(d.pushes, c)
	return nil
}

// trace is what the driver was told, without the pushes that repeat the
// one before: saying the same thing again changes nothing in the field.
func (d *traceDriver) trace() []nio.Values {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []nio.Values
	for _, p := range d.pushes {
		if len(out) == 0 || !reflect.DeepEqual(out[len(out)-1], p) {
			out = append(out, p)
		}
	}
	return out
}

// values is the trace of one output.
func (d *traceDriver) values(name string) []any {
	var out []any
	for _, p := range d.trace() {
		if v := p[name]; len(out) == 0 || !reflect.DeepEqual(out[len(out)-1], v) {
			out = append(out, v)
		}
	}
	return out
}

func (d *traceDriver) forget() {
	d.mu.Lock()
	d.pushes = nil
	d.mu.Unlock()
}

// parkClock parks the next program that reads the clock, whichever task it
// is, and can be armed again.
type parkClock struct {
	mu               sync.Mutex
	entered, release chan struct{}
	fail             bool // panic instead of parking
}

func (c *parkClock) Now() time.Time {
	pcs := make([]uintptr, 64)
	frames := goruntime.CallersFrames(pcs[:goruntime.Callers(2, pcs)])
	in := false
	for {
		f, more := frames.Next()
		in = in || strings.HasSuffix(f.Function, ".(*Program).Run")
		if !more {
			break
		}
	}
	if in {
		c.mu.Lock()
		e, r, fail := c.entered, c.release, c.fail
		c.entered, c.release, c.fail = nil, nil, false
		c.mu.Unlock()
		if fail {
			panic("the clock broke")
		}
		if e != nil {
			close(e)
			<-r
		}
	}
	return time.Now()
}

// during runs scan and calls f while its program is parked mid-logic.
func (c *parkClock) during(t testing.TB, scan, f func()) {
	t.Helper()
	e, rel, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	c.mu.Lock()
	c.entered, c.release = e, rel
	c.mu.Unlock()
	go func() { scan(); close(done) }()
	select {
	case <-e:
	case <-time.After(10 * time.Second):
		t.Fatal("setup: the program never read the clock")
	}
	f()
	close(rel)
	<-done
}

// outsideRig is a controller with one tag of every shape the cases use.
type outsideRig struct {
	*Runtime
	clk *parkClock
	drv *traceDriver
}

const outsideVars = `VAR_EXTERNAL
  S : Rec; T : Rec; Tbl : ARRAY[1..4] OF DINT; Grid : ARRAY[2..3] OF Inner;
  SP : REAL; Total : REAL; N : DINT; B : BOOL; Txt : STRING; D : TIME; W : WORD;
  Md : Mode; Ms : Moded; Cnt : DINT;
  Q : DINT; Qb : BOOL; Qs : Inner;
END_VAR
`

func newOutsideRig(t testing.TB, body string, opt ...func(*Options)) *outsideRig {
	t.Helper()
	clk, drv := &parkClock{}, &traceDriver{}
	o := Options{
		Program:   "PROGRAM Main\n" + outsideVars + "VAR wall : LOCAL_TIME; END_VAR\nwall();\n" + body + "\nCnt := Cnt + 1;\nEND_PROGRAM",
		Libraries: []string{outsideLib},
		Driver:    drv, Clock: clk,
		Tags: []TagDef{
			Typed("S", RoleState, "Rec"), Typed("T", RoleState, "Rec"),
			Typed("Tbl", RoleState, "ARRAY[1..4] OF DINT"), Typed("Grid", RoleState, "ARRAY[2..3] OF Inner"),
			Typed("SP", RoleSetpoint, "REAL"), Typed("Total", RoleState, "REAL"),
			Typed("N", RoleState, "DINT"), Typed("B", RoleState, "BOOL"), Typed("Txt", RoleState, "STRING"),
			Typed("D", RoleState, "TIME"), Typed("W", RoleState, "WORD"),
			Typed("Md", RoleState, "Mode"), Typed("Ms", RoleState, "Moded"), Typed("Cnt", RoleState, "DINT"),
			Typed("Q", RoleOutput, "DINT"), Typed("Qb", RoleOutput, "BOOL"), Typed("Qs", RoleOutput, "Inner"),
		},
	}
	for _, f := range opt {
		f(&o)
	}
	r, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return &outsideRig{Runtime: r, clk: clk, drv: drv}
}

func withTask(name, body string) func(*Options) {
	return func(o *Options) {
		o.Tasks = append(o.Tasks, Task{Name: name, Scan: time.Hour, Libraries: []string{outsideLib},
			Program: "PROGRAM " + name + "\n" + outsideVars + "VAR wall : LOCAL_TIME; END_VAR\nwall();\n" + body + "\nEND_PROGRAM"})
	}
}

// put is an accepted front-door write.
func (r *outsideRig) put(t testing.TB, path string, v any) {
	t.Helper()
	if err := r.Tags().Write([]WriteOp{{Path: path, Value: v}})[0]; err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func (r *outsideRig) want(t testing.TB, path string, want any) {
	t.Helper()
	if got, ok := r.Tags().ReadPath(path); !ok || got != want {
		t.Errorf("%s = %v (%T), want %v", path, got, got, want)
	}
}

// forces is the force table as the API reports it, without its times.
func (r *outsideRig) forceState() string {
	var out []string
	for _, f := range r.Tags().Forces() {
		out = append(out, fmt.Sprint(f.Name, "=", f.Value, " actual ", f.Actual))
	}
	return strings.Join(out, "; ")
}

type outsideCase struct {
	name  string
	body  string                            // the main program's, every scan
	setup func(t testing.TB, r *outsideRig) // before the scan in question
	write func(t testing.TB, r *outsideRig) // the outside write
	check func(t testing.TB, r *outsideRig) // what must hold right after both
}

func outsideCases() []outsideCase {
	w := func(path string, v any) func(testing.TB, *outsideRig) {
		return func(t testing.TB, r *outsideRig) { t.Helper(); r.put(t, path, v) }
	}
	is := func(kv ...any) func(testing.TB, *outsideRig) {
		return func(t testing.TB, r *outsideRig) {
			t.Helper()
			for i := 0; i < len(kv); i += 2 {
				r.want(t, kv[i].(string), kv[i+1])
			}
		}
	}
	return []outsideCase{
		// What a user lost.
		{"setpoint clamped in place", "SP := LIMIT(0.0, SP, 100.0);", w("SP", 5.0), w("SP", 11.0), is("SP", 11.0)},
		{"totalizer reset", "Total := Total + 1.0;", w("Total", 5.0), w("Total", 0.0), is("Total", 0.0)},
		{"command the program resets", "IF B THEN N := N + 1; END_IF;\nB := FALSE;", nil, w("B", true), is("B", true)},
		{"a tag the program only reads", "Total := SP;", nil, w("SP", 4.0), is("SP", 4.0)},
		{"a tag the program assigns at times", "IF Cnt = 1 THEN N := 5; END_IF;", nil, w("N", 9), is("N", int64(9))},
		{"text", "Txt := 'program';", nil, w("Txt", "client"), is("Txt", "client")},
		{"time", "D := T#5s;", nil, w("D", "T#9s"), is("D", int64(9000))},
		{"enumeration by name", "Md := Mode#Clean;", nil, w("Md", "Run"), is("Md", "Run")},
		{"another spelling", "SP := 1.0;", nil, w("sp", 7.0), is("SP", 7.0)},

		// Members and elements: the program's siblings stay the program's.
		{"member", "S.A := 5; S.B := 6;", nil, w("S.A", 100), is("S.A", int64(100), "S.B", int64(6))},
		{"member, another spelling", "S.A := 5; S.B := 6;", nil, w("s.a", 100), is("S.A", int64(100), "S.B", int64(6))},
		{"nested member", "S.In.X := 5; S.In.Y := 6;", nil, w("S.In.Y", 100), is("S.In.X", int64(5), "S.In.Y", int64(100))},
		{"element, lower bound 1", "Tbl[1] := 1; Tbl[2] := 2; Tbl[3] := 3;", nil, w("Tbl[2]", 50), is("Tbl[1]", int64(1), "Tbl[2]", int64(50), "Tbl[3]", int64(3))},
		{"member of an element", "Grid[2].X := 1; Grid[3].X := 2; Grid[3].Y := 3;", nil, w("Grid[3].X", 50), is("Grid[2].X", int64(1), "Grid[3].X", int64(50), "Grid[3].Y", int64(3))},
		{"object names two of three", "S.A := 1; S.B := 2; S.Word := 3; S.In.X := 4; S.In.Y := 5;", nil,
			w("S", map[string]any{"A": 50, "in": map[string]any{"Y": 51}}),
			is("S.A", int64(50), "S.B", int64(2), "S.Word", int64(3), "S.In.X", int64(4), "S.In.Y", int64(51))},
		{"object that names nothing", "S.A := 1;", nil, w("S", map[string]any{}), is("S.A", int64(1))},
		{"short list", "Tbl[1] := 1; Tbl[2] := 2; Tbl[3] := 3;", nil, w("Tbl", []any{50, 51}), is("Tbl[1]", int64(50), "Tbl[2]", int64(51), "Tbl[3]", int64(3))},
		{"null entry", "Tbl[1] := 1; Tbl[2] := 2; Tbl[3] := 3;", nil, w("Tbl", []any{50, nil, 52}), is("Tbl[1]", int64(50), "Tbl[2]", int64(2), "Tbl[3]", int64(52))},
		{"list of objects", "Grid[2].X := 1; Grid[2].Y := 2; Grid[3].X := 3;", nil,
			w("Grid", []any{map[string]any{"Y": 50}}), is("Grid[2].X", int64(1), "Grid[2].Y", int64(50), "Grid[3].X", int64(3))},
		{"enumerated member by name", "Ms.M := Mode#Clean; Ms.N := 4;", nil, w("Ms.M", "Run"), is("Ms.M", "Run", "Ms.N", int64(4))},
		{"whole tag assigned", "S := T;", w("T.B", 2), w("S.A", 50), is("S.A", int64(50), "S.B", int64(2))},
		{"whole member assigned", "S.In := T.In;", w("T.In.X", 2), w("S.In.Y", 51), is("S.In.X", int64(2), "S.In.Y", int64(51))},

		// D1: a client sends a whole word, so the whole word is its.
		{"a bit the program sets", "W.3 := TRUE;", nil, w("W", 32), is("W", int64(32))},
		{"a bit in a member", "S.Word.3 := TRUE; S.A := 4;", nil, w("S.Word", 32), is("S.Word", int64(32), "S.A", int64(4))},
		{"clearing a word the program sets bits in", "W.3 := TRUE;", w("W", 255), w("W", 0), is("W", int64(0))},

		// A write that changes nothing in the store is still the last word.
		{"a write of the value it holds", "SP := 9.0;", func(t testing.TB, r *outsideRig) { t.Helper(); r.Scan(); r.put(t, "SP", 5.0) }, w("SP", 5.0), is("SP", 5.0)},
		{"an import of the value it holds", "SP := 9.0;", nil, func(t testing.TB, r *outsideRig) {
			t.Helper()
			v, _ := r.Tags().ReadPath("SP")
			if out := r.Tags().WriteSet([]WriteOp{{Path: "SP", Value: 0.0}}, "x", false); out[0].Err != nil {
				t.Fatalf("import over %v: %+v", v, out)
			}
		}, is("SP", 0.0)},
		{"an import of two members", "S.A := 1; S.B := 2; S.Word := 3;", nil, func(t testing.TB, r *outsideRig) {
			t.Helper()
			if out := r.Tags().WriteSet([]WriteOp{{Path: "S.A", Value: 50}, {Path: "S.B", Value: 51}}, "x", false); out[0].Err != nil || out[1].Err != nil {
				t.Fatalf("import: %+v", out)
			}
		}, is("S.A", int64(50), "S.B", int64(51), "S.Word", int64(3))},
		{"a dry run writes nothing", "SP := 9.0;", nil, func(t testing.TB, r *outsideRig) {
			r.Tags().WriteSet([]WriteOp{{Path: "SP", Value: 1.0}}, "x", true)
		}, is("SP", 9.0)},
		{"a refused write leaves the program's", "SP := 9.0;", nil, func(t testing.TB, r *outsideRig) {
			t.Helper()
			if err := r.Tags().Write([]WriteOp{{Path: "SP", Value: "no number"}})[0]; err == nil {
				t.Fatal("setup: the write was taken")
			}
		}, is("SP", 9.0)},

		// A Go host's calls.
		{"Set", "SP := 9.0;", nil, func(_ testing.TB, r *outsideRig) { r.Tags().Set("SP", 1.0) }, is("SP", 1.0)},
		{"Set of an enumeration", "Md := Mode#Clean;", nil, func(_ testing.TB, r *outsideRig) { r.Tags().Set("Md", "Run") }, is("Md", "Run")},
		{"Set of a member", "S.A := 9; S.B := 8;", nil, func(_ testing.TB, r *outsideRig) { r.Tags().Set("S.A", 1) }, is("S.A", int64(1), "S.B", int64(8))},
		{"SetReal", "SP := 9.0;", nil, func(_ testing.TB, r *outsideRig) { r.Tags().SetReal("SP", 1.0) }, is("SP", 1.0)},
		{"SetBool", "B := FALSE;", nil, func(_ testing.TB, r *outsideRig) { r.Tags().SetBool("B", true) }, is("B", true)},
		{"SetPath", "S.A := 9; S.B := 8;", nil, func(t testing.TB, r *outsideRig) {
			if err := r.Tags().SetPath("S.A", 1); err != nil {
				t.Fatal(err)
			}
		}, is("S.A", int64(1), "S.B", int64(8))},
		{"SetPath under a force", "S.A := 9; S.B := 8;", func(t testing.TB, r *outsideRig) {
			if err := r.Tags().Force("S.A", 77); err != nil {
				t.Fatal(err)
			}
		}, func(t testing.TB, r *outsideRig) {
			if err := r.Tags().SetPath("S.A", 1); err != nil {
				t.Fatal(err)
			}
		}, is("S.A", int64(77), "S.B", int64(8))},
		{"a write beside a force", "S.A := 9; S.B := 8;", func(t testing.TB, r *outsideRig) {
			if err := r.Tags().Force("S.A", 77); err != nil {
				t.Fatal(err)
			}
		}, w("S.B", 1), is("S.A", int64(77), "S.B", int64(1))},

		// Outputs (D2): the driver's trace is compared too.
		{"output assigned every scan", "Q := 5;", nil, w("Q", 100), is("Q", int64(100))},
		{"output assigned once", "IF Cnt = 0 THEN Q := 5; END_IF;", nil, w("Q", 100), is("Q", int64(100))},
		{"output rewritten to what it held", "IF Cnt = 1 THEN Q := 5; END_IF;", func(t testing.TB, r *outsideRig) { t.Helper(); r.put(t, "Q", 4); r.Scan() }, w("Q", 4), is("Q", int64(4))},
		{"output still at its seed", "IF Cnt = 0 THEN Q := 5; END_IF;", nil, w("Q", 0), is("Q", int64(0))},
		{"struct output, both members", "Qs.X := 5; Qs.Y := 6;", nil, w("Qs.X", 100), is("Qs.X", int64(100), "Qs.Y", int64(6))},
		{"struct output whole", "Qs.X := 5; Qs.Y := 6;", nil, w("Qs", map[string]any{"X": 1, "Y": 2}), is("Qs.X", int64(1), "Qs.Y", int64(2))},
	}
}

func TestOutsideWriteMidScanEqualsWriteAfterTheScan(t *testing.T) {
	for _, c := range outsideCases() {
		t.Run(c.name, func(t *testing.T) {
			type seen struct {
				Stores [3]map[string]any
				Forces string
				Driver []nio.Values
			}
			run := func(mid bool) seen {
				t.Helper()
				r := newOutsideRig(t, c.body)
				if c.setup != nil {
					c.setup(t, r)
				}
				if mid {
					r.clk.during(t, r.Scan, func() { c.write(t, r) })
				} else {
					r.Scan()
					c.write(t, r)
				}
				c.check(t, r)
				var s seen
				s.Stores[0], s.Forces = r.Tags().All(), r.forceState()
				r.Scan()
				s.Stores[1] = r.Tags().All()
				r.Scan()
				s.Stores[2] = r.Tags().All()
				s.Driver = r.drv.trace()
				return s
			}
			after := run(false)
			if t.Failed() {
				t.Fatal("the case itself is wrong: this is a write between two scans")
			}
			mid := run(true)
			for i := range after.Stores {
				if !reflect.DeepEqual(mid.Stores[i], after.Stores[i]) {
					t.Errorf("store %d scans later:\n mid-scan  %v\n after it  %v", i, mid.Stores[i], after.Stores[i])
				}
			}
			if mid.Forces != after.Forces {
				t.Errorf("forces: mid-scan %s, after it %s", mid.Forces, after.Forces)
			}
			if !reflect.DeepEqual(mid.Driver, after.Driver) {
				t.Errorf("the driver got\n mid-scan  %v\n after it  %v", mid.Driver, after.Driver)
			}
		})
	}
}

// The driver never sees a client's value on an output the program assigns on
// every scan (an interlock), and it does see one on an output the program
// assigned that once: the push after the one that carried the program's
// value must happen, although nothing moves in between.
func TestOutsideWriteOfAnOutputReachesTheDriverAfterTheProgramsValue(t *testing.T) {
	r := newOutsideRig(t, "Q := 5;")
	r.clk.during(t, r.Scan, func() { r.put(t, "Q", 100) })
	r.want(t, "Q", int64(100))
	for range 3 {
		r.Scan()
	}
	if got, want := r.drv.values("Q"), []any{int64(5)}; !reflect.DeepEqual(got, want) {
		t.Errorf("assigned every scan: the driver got %v, want %v", got, want)
	}

	r = newOutsideRig(t, "IF Cnt = 0 THEN Q := 5; END_IF;")
	r.clk.during(t, r.Scan, func() { r.put(t, "Q", 100) })
	for range 3 {
		r.Scan()
	}
	if got, want := r.drv.values("Q"), []any{int64(5), int64(100)}; !reflect.DeepEqual(got, want) {
		t.Errorf("assigned once: the driver got %v, want %v", got, want)
	}
	// Then the driver holds what the store does, and the scans are silent.
	r.drv.forget()
	r.Scan()
	if got := r.drv.trace(); got != nil {
		t.Errorf("nothing moved, yet the driver got %v", got)
	}
}

// Two members of one output, one the program assigned in that scan and one it
// left alone: both are held back, each at its own value, in one push.
func TestOutsideWriteOfAStructOutputHoldsBackOnlyItsPart(t *testing.T) {
	r := newOutsideRig(t, "IF Cnt = 1 THEN Qs.X := 5; END_IF;")
	r.put(t, "Qs", map[string]any{"X": 1, "Y": 2})
	r.Scan()
	r.drv.forget()
	r.clk.during(t, r.Scan, func() { r.put(t, "Qs.X", 100); r.put(t, "Qs.Y", 101) })
	r.Scan()
	want := []any{map[string]any{"X": int64(5), "Y": int64(2)}, map[string]any{"X": int64(100), "Y": int64(101)}}
	if got := r.drv.values("Qs"); !reflect.DeepEqual(got, want) {
		t.Errorf("the driver got %v, want %v", got, want)
	}
}

// A member another task moves between the commit and the push goes out as it
// is then, beside the member held back.
func TestHeldBackOutputTakesTheOtherMembersFromTheStore(t *testing.T) {
	r := newOutsideRig(t, "Qs.X := 5; Qs.Y := 6;", withTask("Side", "Qs.Y := 101;"))
	r.clk.during(t, func() { _ = r.prog.Run(r.tags) }, func() { r.put(t, "Qs.X", 100) })
	if err := r.ScanTask("Side"); err != nil {
		t.Fatal(err)
	}
	out := nio.Values{}
	r.tags.readMany(r.outputs, out)
	r.tags.pushHeldBack(r.outputs, out)
	got, _ := out["Qs"].(ir.Value)
	if want := (map[string]any{"X": int64(5), "Y": int64(101)}); !reflect.DeepEqual(plain(got), want) {
		t.Errorf("the push carries %v, want %v", plain(got), want)
	}
}

// A force or a substitute that lands after the client's write covers the
// program's value in that push as it covers everything else.
func TestHeldBackOutputIsUnderAForceAndASubstitute(t *testing.T) {
	layers := map[string]func(t *testing.T, r *outsideRig, path string, v any){
		"force": func(t *testing.T, r *outsideRig, path string, v any) {
			if err := r.Tags().Force(path, v); err != nil {
				t.Fatal(err)
			}
		},
		// Only an input can be substituted today; the store's layering does
		// not depend on that.
		"substitute": func(t *testing.T, r *outsideRig, path string, v any) {
			r.tags.mu.Lock()
			_, _, err := r.tags.substituteLocked(path, v, subEntry{})
			r.tags.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, lay := range layers {
		t.Run(name, func(t *testing.T) {
			r := newOutsideRig(t, "Q := 5; Qs.X := 6; Qs.Y := 7;")
			r.clk.during(t, r.Scan, func() {
				r.put(t, "Q", 100)
				r.put(t, "Qs.X", 101)
				r.put(t, "Qs.Y", 102)
				lay(t, r, "Q", 77)
				lay(t, r, "Qs.X", 78)
			})
			if got, want := r.drv.values("Q"), []any{int64(77)}; !reflect.DeepEqual(got, want) {
				t.Errorf("Q: the driver got %v, want %v", got, want)
			}
			if got, want := r.drv.values("Qs"), []any{map[string]any{"X": int64(78), "Y": int64(7)}}; !reflect.DeepEqual(got, want) {
				t.Errorf("Qs: the driver got %v, want %v", got, want)
			}
		})
	}
}

// The program's held-back value goes out in that scan's push or never: not
// after a push the driver refused, nor after a scan that did not push.
func TestHeldBackOutputIsPushedOnceOrNever(t *testing.T) {
	const once = "IF Cnt = 1 THEN Q := 5; END_IF;"
	t.Run("the push failed", func(t *testing.T) {
		r := newOutsideRig(t, once)
		r.Scan()
		r.drv.forget()
		r.clk.during(t, r.Scan, func() { r.put(t, "Q", 100); r.drv.fail = true })
		r.Scan()
		if got, want := r.drv.values("Q"), []any{int64(100)}; !reflect.DeepEqual(got, want) {
			t.Errorf("the driver got %v, want %v", got, want)
		}
	})
	t.Run("not the leader any more", func(t *testing.T) {
		lead := &atomicLead{}
		lead.on.Store(true)
		r := newOutsideRig(t, once, func(o *Options) { o.Coordinator = lead })
		r.Scan()
		r.drv.forget()
		r.clk.during(t, r.Scan, func() { r.put(t, "Q", 100); lead.on.Store(false) })
		if got := r.drv.trace(); got != nil {
			t.Fatalf("pushed without the lease: %v", got)
		}
		lead.on.Store(true)
		r.Scan()
		if got, want := r.drv.values("Q"), []any{int64(100)}; !reflect.DeepEqual(got, want) {
			t.Errorf("the driver got %v, want %v", got, want)
		}
	})
	t.Run("the takeover hold", func(t *testing.T) {
		r := newOutsideRig(t, once)
		r.Scan()
		r.drv.forget()
		r.hold.cfg = &TakeoverHold{Release: "B", Max: time.Hour}
		r.hold.holding, r.hold.since = true, time.Now()
		r.clk.during(t, r.Scan, func() { r.put(t, "Q", 100) })
		if got := r.drv.trace(); got != nil {
			t.Fatalf("pushed while holding: %v", got)
		}
		r.put(t, "B", true) // the release tag, here any BOOL
		r.Scan()
		if got, want := r.drv.values("Q"), []any{int64(100)}; !reflect.DeepEqual(got, want) {
			t.Errorf("the driver got %v, want %v", got, want)
		}
	})
}

// An output a side task assigns is pushed by the main scan, after that
// task's commit: the client's value stands in the store and goes out, as a
// write made after the commit does.
func TestOutsideWriteOfASideTasksOutputGoesOut(t *testing.T) {
	r := newOutsideRig(t, "N := N;", withTask("Side", "Q := 5;"))
	r.Scan()
	r.drv.forget()
	side := func() {
		if err := r.ScanTask("Side"); err != nil {
			t.Error(err)
		}
	}
	r.clk.during(t, side, func() { r.put(t, "Q", 100) })
	r.Scan()
	if got, want := r.drv.values("Q"), []any{int64(100)}; !reflect.DeepEqual(got, want) {
		t.Errorf("the driver got %v, want %v", got, want)
	}
}

// Three writers: the main scan assigns X, a client writes it meanwhile, and
// another task, which has read the client's value, assigns it after that.
// The store ends at the task's value: the order main, client, task. Without
// the client the last commit wins, as ever.
func TestOutsideWriteThenAnotherTasksCommit(t *testing.T) {
	for _, client := range []bool{false, true} {
		r := newOutsideRig(t, "IF Cnt = 0 THEN Q := 5; S.A := 5; END_IF;", withTask("Side", "Q := Q + 1; S.A := S.A + 1;"))
		side := func() {
			if err := r.ScanTask("Side"); err != nil {
				t.Error(err)
			}
		}
		want := int64(5)
		r.clk.during(t, r.Scan, func() {
			if client {
				r.put(t, "Q", 100)
				r.put(t, "S.A", 100)
				want = 101
			}
			side()
		})
		r.want(t, "Q", want)
		r.want(t, "S.A", want)
		// Whatever this scan's push carried, the next one brings the driver
		// to the store's value, though nothing moves in between.
		r.Scan()
		if got := r.drv.values("Q"); len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("client %v: the driver got %v, want it to end at %v", client, got, want)
		}
	}
}

// A tag a Go host creates while a scan that assigns it runs, in the
// program's spelling and in another.
func TestSetOfANewTagMidScan(t *testing.T) {
	for _, name := range []string{"Fresh", "fresh"} {
		clk := &parkClock{}
		r, err := New(Options{
			Program: "PROGRAM Main\nVAR_EXTERNAL Fresh : REAL; END_VAR\nVAR wall : LOCAL_TIME; END_VAR\nFresh := 5.0;\nwall();\nEND_PROGRAM",
			Clock:   clk,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := r.Tags().Canonical("Fresh"); ok {
			t.Skip("the tag exists before the first scan")
		}
		clk.during(t, r.Scan, func() { r.Tags().Set(name, 9.0) })
		if got := r.Tags().Real("Fresh"); got != 9 {
			t.Errorf("Set(%q) mid-scan: %v after the commit, want 9", name, got)
		}
	}
}

// A tag whose own name holds a dot is not the member that name spells.
func TestOutsideWriteOfADottedTagLeavesTheMember(t *testing.T) {
	r := newOutsideRig(t, "S.A := 5;", func(o *Options) { o.Seed = map[string]any{"S.A": 1.0} })
	r.clk.during(t, r.Scan, func() { r.put(t, "S.A", 9.0) })
	v, err := r.Tags().ReadGlobal("S")
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Fld[0].I; got != 5 {
		t.Errorf("S's member A = %d, want the program's 5", got)
	}
	if got := r.Tags().Real("S.A"); got != 9 {
		t.Errorf("the tag S.A = %v, want the client's 9", got)
	}
}

// A view is open to marks only while its scan runs: closed by the commit,
// by a commit with nothing to land, by a logic fault and by a panic, and
// empty at the next scan.
func TestOutsideWriteMarksOnlyScansInProgress(t *testing.T) {
	marks := func(r *outsideRig) int {
		r.tags.mu.Lock()
		defer r.tags.mu.Unlock()
		n := 0
		for _, v := range r.tags.views {
			n += len(v.outside)
		}
		return n
	}
	for _, c := range []struct {
		name, body string
		scan       func(t *testing.T, r *outsideRig)
	}{
		{"a commit", "SP := 1.0;", func(_ *testing.T, r *outsideRig) { r.Scan() }},
		{"a logic fault", "N := 1; Tbl[N + 9] := 1;", func(t *testing.T, r *outsideRig) {
			r.Scan()
			if r.Stats().LogicErrors == 0 {
				t.Fatal("setup: no logic fault")
			}
		}},
		{"a panic", "SP := 1.0;", func(t *testing.T, r *outsideRig) {
			r.Scan()
			r.clk.fail = true
			defer func() {
				if recover() == nil {
					t.Fatal("setup: no panic")
				}
			}()
			_ = r.prog.Run(r.tags)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newOutsideRig(t, c.body)
			c.scan(t, r)
			r.put(t, "SP", 3.0)
			if n := marks(r); n != 0 {
				t.Errorf("a write between two scans left %d marks", n)
			}
		})
	}
	t.Run("nothing to commit", func(t *testing.T) {
		clk := &parkClock{}
		r, err := New(Options{Program: "PROGRAM Main\nVAR_EXTERNAL SP : REAL; END_VAR\nVAR x : REAL; END_VAR\nx := SP;\nEND_PROGRAM",
			Seed: map[string]any{"SP": 1.0}, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		r.Scan()
		r.Tags().Set("SP", 3.0)
		if n := marks(&outsideRig{Runtime: r}); n != 0 {
			t.Errorf("a write between two scans left %d marks", n)
		}
	})
	t.Run("the next scan starts clean", func(t *testing.T) {
		r := newOutsideRig(t, "SP := 1.0;")
		r.clk.during(t, r.Scan, func() { r.put(t, "SP", 3.0) })
		r.want(t, "SP", 3.0)
		r.Scan()
		r.want(t, "SP", 1.0)
	})
	t.Run("a program run against another store", func(t *testing.T) {
		r := newOutsideRig(t, "SP := 1.0;")
		r.Scan()
		if err := r.prog.Run(NewTags()); err == nil {
			t.Log("ran against an empty store")
		}
		if n := len(r.tags.views); n != 0 {
			t.Errorf("the store still lists %d views its program left", n)
		}
	})
}

// Writers hammer setpoints the program clamps in place, a totalizer it adds
// to, and an interlocked output, while two tasks scan. Every write that was
// answered "done" must be what the store holds until its writer writes
// again: the programs only ever assign what they read. Run with -race.
func TestConcurrentOutsideWritesStand(t *testing.T) {
	r := newOutsideRig(t, "SP := LIMIT(0.0, SP, 1.0E9);\nS.A := S.A;\nTotal := Total + 0.0;\nQ := 5;",
		withTask("Side", "S.B := S.B; N := N;"))
	stop := make(chan struct{})
	var scans sync.WaitGroup
	for _, scan := range []func(){r.Scan, func() { _ = r.ScanTask("Side") }} {
		scans.Add(1)
		go func() {
			defer scans.Done()
			for {
				select {
				case <-stop:
					return
				default:
					scan()
				}
			}
		}()
	}
	var writers sync.WaitGroup
	for _, path := range []string{"SP", "S.A", "Total", "S.B", "N"} {
		writers.Add(1)
		go func() {
			defer writers.Done()
			real := path == "SP" || path == "Total"
			for i := 1; i <= 2000; i++ {
				var v, want any = i, int64(i)
				if real {
					v, want = float64(i), float64(i)
				}
				if err := r.Tags().Write([]WriteOp{{Path: path, Value: v}})[0]; err != nil {
					t.Error(err)
					return
				}
				if i%10 == 0 {
					time.Sleep(50 * time.Microsecond) // let a commit land
				}
				if got, _ := r.Tags().ReadPath(path); got != want {
					t.Errorf("%s: wrote %v, accepted, and the store holds %v", path, want, got)
					return
				}
			}
		}()
	}
	writers.Add(1)
	go func() {
		defer writers.Done()
		for i := range 2000 {
			_ = r.Tags().Write([]WriteOp{{Path: "Q", Value: 100 + i}})
		}
	}()
	writers.Wait()
	close(stop)
	scans.Wait()
	r.Scan()
	if got := r.drv.values("Q"); len(got) == 0 || got[len(got)-1] != int64(5) {
		t.Errorf("after a scan with no write in it the driver holds %v, want the program's 5", got)
	}
}
