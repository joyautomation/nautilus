package runtime

import (
	"reflect"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
)

// The rule of outside_write_test.go for a struct instance: an outside write
// that lands mid-scan leaves the instance, and gives the driver, what the
// same write would have just after the scan. Its to: and both: members keep
// their push rules (instance_push.go), so the trace is compared per member.

const outInstLib = `
TYPE Drv : STRUCT
  Start : BOOL;
  Ref   : REAL;
  Reset : BOOL;
  SP    : REAL;
  Speed : REAL;
  Hours : REAL;
  Bad   : BOOL;
END_STRUCT; END_TYPE
`

type outInstRig struct {
	*Runtime
	clk *parkClock
	drv *pushDriver
}

// newOutInstRig: an instance D over a peer that shows SP and Speed, and takes
// SP when accepts is set. It has been scanned twice, so SP is delivered.
func newOutInstRig(t testing.TB, accepts bool, body string, tasks ...string) *outInstRig {
	t.Helper()
	return newOutInstRigWith(t, nil, accepts, body, tasks...)
}

func newOutInstRigWith(t testing.TB, opt func(*Options), accepts bool, body string, tasks ...string) *outInstRig {
	t.Helper()
	clk, drv := &parkClock{}, &pushDriver{in: nio.Values{"D.SP": 10.0, "D.Speed": 1.0}, echo: accepts}
	def := InstanceDef{Members: map[string]MemberDef{
		"Start": {Kind: MemberTo}, "Ref": {Kind: MemberTo}, "Reset": {Kind: MemberTo, Event: true},
		"SP": {Kind: MemberBoth}, "Speed": {Kind: MemberFrom},
		"Bad": {Kind: MemberExpr, Expr: "NOT ACCEPTED(SP)"},
	}}
	const ext = "VAR_EXTERNAL D : Drv; Cnt : DINT; END_VAR\nVAR wall : LOCAL_TIME; END_VAR\nwall();\n"
	o := Options{
		Program:   "PROGRAM Main\n" + ext + body + "\nCnt := Cnt + 1;\nEND_PROGRAM",
		Libraries: []string{outInstLib}, Driver: drv, Clock: clk,
		Tags: []TagDef{InstanceTag("D", "Drv", def), Typed("Cnt", RoleState, "DINT")},
	}
	for _, b := range tasks {
		o.Tasks = append(o.Tasks, Task{Name: "side", Scan: time.Hour, Libraries: []string{outInstLib},
			Program: "PROGRAM Side\n" + ext + b + "\nEND_PROGRAM"})
	}
	if opt != nil {
		opt(&o)
	}
	r, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	r.Scan()
	return &outInstRig{Runtime: r, clk: clk, drv: drv}
}

func (r *outInstRig) put(t testing.TB, path string, v any) {
	t.Helper()
	if err := r.Tags().Write([]WriteOp{{Path: path, Value: v}})[0]; err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// handed is how the pushes from the n-th on moved what the driver was last
// given under key. Being given the same value again moves nothing.
func (r *outInstRig) handed(n int, key string) []any {
	all, before := r.drv.since(0, key), 0
	if before = len(all) - len(r.drv.since(n, key)); before > 0 {
		all = all[before-1:]
	}
	var out []any
	for i, v := range all {
		if i == 0 && before > 0 || i > 0 && v == all[i-1] {
			continue
		}
		out = append(out, v)
	}
	return out
}

func TestOutsideWriteOfAnInstanceMidScanEqualsWriteAfterTheScan(t *testing.T) {
	put := func(path string, v any) func(testing.TB, *outInstRig) {
		return func(t testing.TB, r *outInstRig) { t.Helper(); r.put(t, path, v) }
	}
	// The scan in question is the third: Cnt is 2 in it.
	for _, c := range []struct {
		name    string
		body    string
		refuses bool // the peer keeps its own SP
		write   func(testing.TB, *outInstRig)
		path    string // the member the case is about
		store   any    // what the store holds right after
		handed  []any  // what the driver got from that scan on
		still   bool   // it got nothing new: the program decides every scan
	}{
		{name: "memory", body: "D.Hours := D.Hours + 1.0;", write: put("D.Hours", 0.0), path: "D.Hours", store: 0.0},
		{name: "to:, assigned every scan", body: "D.Ref := 5.0;", write: put("D.Ref", 100.0), path: "D.Ref", store: 100.0, still: true},
		{name: "to:, assigned once", body: "IF Cnt = 2 THEN D.Ref := 5.0; END_IF;", write: put("D.Ref", 100.0), path: "D.Ref", store: 100.0, handed: []any{5.0, 100.0}},
		{name: "to:, written back to what it held", body: "IF Cnt = 0 THEN D.Ref := 4.0; ELSIF Cnt = 2 THEN D.Ref := 5.0; END_IF;",
			write: put("D.Ref", 4.0), path: "D.Ref", store: 4.0, handed: []any{5.0, 4.0}},
		{name: "to:, an object", body: "D.Ref := 5.0; D.Start := TRUE;", write: put("D", map[string]any{"Ref": 100.0}), path: "D.Start", store: true, still: true},
		{name: "both:, assigned every scan", body: "D.SP := 5.0;", write: put("D.SP", 100.0), path: "D.SP", store: 100.0, still: true},
		{name: "both:, assigned once", body: "IF Cnt = 2 THEN D.SP := 5.0; END_IF;", write: put("D.SP", 100.0), path: "D.SP", store: 100.0, handed: []any{5.0, 100.0}},
		{name: "both:, clamped in place", body: "D.SP := LIMIT(0.0, D.SP, 200.0);", write: put("D.SP", 100.0), path: "D.SP", store: 100.0, handed: []any{100.0}},
		{name: "both:, assigned every scan, refused", body: "D.SP := 5.0;", refuses: true, write: put("D.SP", 100.0), path: "D.SP", store: 100.0, still: true},
		{name: "both:, assigned once, refused", body: "IF Cnt = 2 THEN D.SP := 5.0; END_IF;", refuses: true, write: put("D.SP", 100.0), path: "D.SP", store: 100.0, handed: []any{5.0, 100.0}},
		{name: "event:, held FALSE by the program", body: "D.Reset := FALSE;", write: put("D.Reset", true), path: "D.Reset", store: true},
		{name: "event:, cleared once", body: "IF Cnt = 2 THEN D.Reset := FALSE; END_IF;", write: put("D.Reset", true), path: "D.Reset", store: true, handed: []any{true}},
		{name: "a force after it", body: "D.Ref := 5.0;", write: func(t testing.TB, r *outInstRig) {
			t.Helper()
			r.put(t, "D.Ref", 100.0)
			if err := r.Tags().Force("D.Ref", 77.0); err != nil {
				t.Fatal(err)
			}
		}, path: "D.Ref", store: 77.0},
	} {
		t.Run(c.name, func(t *testing.T) {
			type seen struct {
				Stores [4]map[string]any
				Handed map[string][]any
				Live   any
			}
			run := func(mid bool) seen {
				t.Helper()
				r := newOutInstRig(t, !c.refuses, c.body)
				n := r.drv.count()
				if mid {
					r.clk.during(t, r.Scan, func() { c.write(t, r) })
				} else {
					r.Scan()
					c.write(t, r)
				}
				if got, _ := r.Tags().ReadPath(c.path); got != c.store {
					t.Errorf("%s = %v right after, want %v", c.path, got, c.store)
				}
				s := seen{Handed: map[string][]any{}}
				for i := range s.Stores {
					if i > 0 {
						r.Scan()
					}
					s.Stores[i] = r.Tags().All()
				}
				for _, k := range []string{"D.Start", "D.Ref", "D.Reset", "D.SP"} {
					s.Handed[k] = r.handed(n, k)
				}
				if f := r.Tags().Forces(); len(f) > 0 {
					s.Live = f[0].Actual
				}
				return s
			}
			after, mid := run(false), run(true)
			for i := range after.Stores {
				if !reflect.DeepEqual(mid.Stores[i], after.Stores[i]) {
					t.Errorf("store %d scans later:\n mid-scan  %v\n after it  %v", i, mid.Stores[i], after.Stores[i])
				}
			}
			if mid.Live != after.Live {
				t.Errorf("under the force: mid-scan %v, after it %v", mid.Live, after.Live)
			}
			if (c.handed != nil || c.still) && !reflect.DeepEqual(mid.Handed[c.path], c.handed) {
				t.Errorf("%s: the driver got %v, want %v", c.path, mid.Handed[c.path], c.handed)
			}
			if c.name == "a force after it" {
				// Only here do the two orders differ: the force covers this
				// scan's push, and a write made after it was too late to.
				if got, want := mid.Handed["D.Ref"], []any{77.0}; !reflect.DeepEqual(got, want) {
					t.Errorf("the driver got %v, want %v", got, want)
				}
				return
			}
			if !reflect.DeepEqual(mid.Handed, after.Handed) {
				t.Errorf("the driver got\n mid-scan  %v\n after it  %v", mid.Handed, after.Handed)
			}
		})
	}
}

// A command held back from the store goes out in that scan's push or never,
// and the client's goes out after it whether or not that push was made.
func TestOutsideCommandAfterAFailedPush(t *testing.T) {
	for _, path := range []string{"D.Ref", "D.SP"} {
		member := path[2:]
		r := newOutInstRig(t, true, "IF Cnt = 2 THEN D."+member+" := 5.0; END_IF;")
		n := r.drv.count()
		r.clk.during(t, r.Scan, func() {
			r.put(t, path, 100.0)
			r.drv.mu.Lock()
			r.drv.fail = true
			r.drv.mu.Unlock()
		})
		r.drv.mu.Lock()
		r.drv.fail = false
		r.drv.mu.Unlock()
		failed := r.drv.count()
		r.Scan()
		r.Scan()
		if got, want := r.handed(n, path), []any{5.0, 100.0}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the pushes tried %v, want %v", path, got, want)
		}
		if got, want := r.handed(failed, path), []any{100.0}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: after the failed push the driver got %v, want %v", path, got, want)
		}
		if got, _ := r.Tags().ReadPath(path); got != 100.0 {
			t.Errorf("%s = %v, want 100", path, got)
		}
	}
}

// A command a side task assigns, with a client's write of it during that
// task's scan: the client's is the one command, as after the commit.
func TestOutsideCommandOverASideTasks(t *testing.T) {
	for _, path := range []string{"D.Ref", "D.SP"} {
		r := newOutInstRig(t, true, "", "D."+path[2:]+" := 5.0;")
		n := r.drv.count()
		r.clk.during(t, func() {
			if err := r.ScanTask("side"); err != nil {
				t.Error(err)
			}
		}, func() { r.put(t, path, 100.0) })
		r.Scan()
		r.Scan()
		if got, want := r.handed(n, path), []any{100.0}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the driver got %v, want %v", path, got, want)
		}
		if got, _ := r.Tags().ReadPath(path); got != 100.0 {
			t.Errorf("%s = %v, want 100", path, got)
		}
	}
}

// A global block instance is its caller's: the front door takes no write of
// a pin or of the whole, mid-scan or not, so no mark can stand against the
// instance's own commit.
func TestOutsideWriteOfABlockInstanceIsRefusedMidScan(t *testing.T) {
	clk := &parkClock{}
	r, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL C1 : Cnt; END_VAR\nVAR wall : LOCAL_TIME; END_VAR\nwall();\nC1(IN := TRUE);\nEND_PROGRAM",
		Libraries: []string{viewLib}, Driver: nio.NewMemory(), Clock: clk,
		Tags: []TagDef{Typed("C1", RoleState, "Cnt")},
	})
	if err != nil {
		t.Fatal(err)
	}
	clk.during(t, r.Scan, func() {
		for _, op := range []WriteOp{{Path: "C1.IN", Value: false}, {Path: "C1", Value: map[string]any{"IN": false}}} {
			if err := r.Tags().Write([]WriteOp{op})[0]; err == nil {
				t.Errorf("a write of %s was taken", op.Path)
			}
		}
	})
	if v, ok := r.Tags().ReadPath("C1.IN"); ok && v != true {
		t.Errorf("C1.IN = %v after the scan, want the caller's TRUE", v)
	}
}

// The same while the main scans go on: the peer takes the client's command
// and then moves off it, so the member is the peer's again. The side task's
// commit, which leaves it alone, commands nothing either: handing the peer's
// own value back would undo what it does next.
func TestASideTasksHeldCommitCommandsNothing(t *testing.T) {
	r := newOutInstRig(t, true, "", "D.SP := 5.0;")
	n := 0
	r.clk.during(t, func() {
		if err := r.ScanTask("side"); err != nil {
			t.Error(err)
		}
	}, func() {
		r.put(t, "D.SP", 100.0)
		r.Scan() // handed over
		r.Scan() // the peer shows it
		r.drv.set("D.SP", 120.0)
		r.Scan() // the peer moved off it
		n = r.drv.count()
	})
	r.Scan()
	r.drv.ask() // every output, so a command still standing would show
	r.Scan()
	if got := r.drv.since(n, "D.SP"); got != nil {
		t.Errorf("the driver was handed %v, want nothing: the member is the peer's", got)
	}
	if got, _ := r.Tags().ReadPath("D.SP"); got != 120.0 {
		t.Errorf("D.SP = %v, want the peer's 120", got)
	}
}
