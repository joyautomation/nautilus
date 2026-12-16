package runtime

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// The rule of outside.go as one comparison: whatever lands during a main
// scan (writes by a client and a Go host, forces, another task's scan) ends
// where the same things in the same order end just after that scan.

// orderCase is one run. win lands in the push window at point p, gap while
// the driver takes that scan's push: the window is shut then, and the
// commands of win still wait. Each is a list of orderOps and of "s" (the side
// task scans) or "s<op>" (the op lands during that task's scan). In the window
// that counts as just after the task's scan. With the window shut it is what
// it is between two main scans.
type orderCase struct {
	main, side string
	refused    bool   // the peer has refused D.SP := 50 and shows 10
	before     string // an op a scan earlier, or ""
	p          windowPoint
	win, gap   []string
}

func (c orderCase) String() string {
	return fmt.Sprintf("main %q, side %q, refused=%v, %v: %v, then during the push %v", c.main, c.side, c.refused, c.p, c.win, c.gap)
}

var orderOps = map[string]func(*Tags){
	"client SP=50":         func(t *Tags) { t.Write([]WriteOp{{Path: "D.SP", Value: 50.0}}) },
	"client SP=70":         func(t *Tags) { t.Write([]WriteOp{{Path: "D.SP", Value: 70.0}}) },
	"client SP=90":         func(t *Tags) { t.Write([]WriteOp{{Path: "D.SP", Value: 90.0}}) },
	"client Ref=100":       func(t *Tags) { t.Write([]WriteOp{{Path: "D.Ref", Value: 100.0}}) },
	"client SP=70,Ref=100": func(t *Tags) { t.Write([]WriteOp{{Path: "D", Value: map[string]any{"SP": 70.0, "Ref": 100.0}}}) },
	"client Reset":         func(t *Tags) { t.Write([]WriteOp{{Path: "D.Reset", Value: true}}) },
	"host SP=50":           func(t *Tags) { _ = t.SetPath("D.SP", 50.0) },
	"host SP=70":           func(t *Tags) { _ = t.SetPath("D.SP", 70.0) },
	"host SP=90":           func(t *Tags) { _ = t.SetPath("D.SP", 90.0) },
	"host SP=50,Ref=101":   func(t *Tags) { _ = t.SetPath("D", map[string]any{"SP": 50.0, "Ref": 101.0}) },
	"host Ref=101":         func(t *Tags) { _ = t.SetPath("D.Ref", 101.0) },
	"force SP=77":          func(t *Tags) { _ = t.Force("D.SP", 77.0) },
	"release SP":           func(t *Tags) { t.Unforce("D.SP") },
	"force Ref=33":         func(t *Tags) { _ = t.Force("D.Ref", 33.0) },
	"release Ref":          func(t *Tags) { t.Unforce("D.Ref") },
	"release all":          func(t *Tags) { t.UnforceAll() },
	"import Ref=101":       func(t *Tags) { t.WriteSet([]WriteOp{{Path: "D.Ref", Value: 101.0}}, "", false) },
	"import SP=10":         func(t *Tags) { t.WriteSet([]WriteOp{{Path: "D.SP", Value: 10.0}}, "", false) },
	"import SP=70":         func(t *Tags) { t.WriteSet([]WriteOp{{Path: "D.SP", Value: 70.0}}, "", false) },
	"import SP=90":         func(t *Tags) { t.WriteSet([]WriteOp{{Path: "D.SP", Value: 90.0}}, "", false) },
	"global SP=90": func(t *Tags) {
		v, _ := t.ReadGlobal("D")
		i, _ := v.Struct.FieldOf("SP")
		v, _ = setAt(v, []int{i}, ir.RealVal(90))
		_ = t.WriteGlobal("D", v)
	},
}

// run returns what the order came to: the store after that scan and the next
// ones, and what the driver holds then.
func (c orderCase) run(t testing.TB, during bool) string {
	t.Helper()
	h := &windowHook{}
	r := newOutInstRigWith(t, c.p.opt(h), !c.refused, c.main, c.side)
	if c.refused {
		refuse(t, r)
	}
	if c.before != "" {
		orderOps[c.before](r.Tags())
		r.Scan()
	}
	r.put(t, "D.Start", true) // so that the scan has something to push
	all := func(ops []string, during bool) {
		for _, op := range ops {
			side := func() {
				if err := r.ScanTask("side"); err != nil {
					t.Error(err)
				}
			}
			switch name, ok := strings.CutPrefix(op, "s<"); {
			case op == "s":
				side()
			case ok && during:
				r.clk.during(t, side, func() { orderOps[strings.TrimSuffix(name, ">")](r.Tags()) })
			case ok:
				side()
				orderOps[strings.TrimSuffix(name, ">")](r.Tags())
			default:
				orderOps[op](r.Tags())
			}
		}
	}
	if during {
		r.drv.during = func() { all(c.gap, true) }
		c.p.in(t, h, r.clk, r.Scan, func() { all(c.win, true) })
		if r.drv.during != nil {
			t.Fatalf("%v: setup: the scan made no push", c)
		}
	} else {
		r.Scan()
		all(c.win, false)
		all(c.gap, true)
	}
	out := fmt.Sprintln(r.Tags().All())
	for range 3 {
		r.Scan()
		out += fmt.Sprintln(r.Tags().All())
	}
	for _, k := range []string{"D.SP", "D.Ref", "D.Reset"} {
		if got := r.drv.since(0, k); len(got) > 0 {
			out += fmt.Sprintln("the driver holds", k, got[len(got)-1])
		}
	}
	return out
}

func (c orderCase) differs(t testing.TB) (during, after string, differ bool) {
	t.Helper()
	during, after = c.run(t, true), c.run(t, false)
	return during, after, during != after
}

// What lands while the driver takes the push comes after the commands that
// still wait for the end of it.
func TestWriteWhileTheDriverTakesThePush(t *testing.T) {
	for _, c := range []struct {
		side     string
		refused  bool
		win, gap []string
	}{
		{"", false, []string{"client SP=70"}, []string{"client SP=90"}},
		{"", false, []string{"client SP=70"}, []string{"host SP=90"}},
		{"", false, []string{"host SP=70"}, []string{"host SP=90"}},
		{"", false, []string{"client SP=70,Ref=100"}, []string{"client SP=90", "host Ref=101"}},
		{"", true, []string{"host SP=70"}, []string{"host SP=50"}},
		{"", true, []string{"host SP=50"}, []string{"client Ref=100"}}, // SP is back at the peer's 10 before Ref is written
		{"D.SP := 9.0;", false, []string{"client SP=70"}, []string{"s"}},
		{"D.SP := 9.0;", false, []string{"client SP=70"}, []string{"s<client SP=90>"}},
		{"D.SP := 50.0;", true, []string{"client SP=70"}, []string{"s"}},
		{"D.Ref := 9.0;", true, []string{"client SP=50"}, []string{"s"}},
		{"", false, []string{"client SP=70"}, []string{"force SP=77"}},
		{"", false, []string{"client SP=70"}, []string{"force SP=77", "release SP"}},
		{"", false, []string{"client SP=70", "force SP=77"}, []string{"release SP", "client SP=90"}},
		{"", false, []string{"client SP=70", "force SP=77"}, []string{"host SP=90", "release SP"}},
		{"", true, []string{"client SP=50", "force SP=77"}, []string{"release SP"}},
		{"", false, []string{"client Ref=100"}, []string{"force Ref=33"}},
		{"", false, []string{"client Ref=100"}, []string{"force Ref=33", "release Ref"}},
		{"", false, []string{"client SP=70", "force SP=77"}, []string{"release all", "host SP=90"}},
		{"", false, []string{"client SP=70"}, []string{"import SP=90"}},
		{"", true, []string{"host SP=50", "client Ref=100"}, []string{"import Ref=101"}},
		{"", false, []string{"client SP=70"}, []string{"global SP=90"}},
	} {
		for _, p := range allPoints {
			o := orderCase{side: c.side, refused: c.refused, p: p, win: c.win, gap: c.gap}
			if during, after, differ := o.differs(t); differ {
				t.Errorf("%v\nit went\n%sand just after the scan\n%s", o, during, after)
			}
		}
	}
}

// An import that names a both: member with the value it shows, while another
// task scans: a command if that task's commit made one, and none if it
// committed the value the peer has refused.
func TestUnchangedImportOfARefusedMember(t *testing.T) {
	for _, c := range []struct{ before, side, op string }{
		{"", "D.SP := 50.0;", "import SP=10"},             // refused: the member stays at the peer's 10
		{"", "D.SP := 9.0;", "import SP=10"},              // another value: 9, and back to 10
		{"client SP=70", "D.SP := 50.0;", "import SP=70"}, // no longer refused: 50, and back to 70
	} {
		for _, p := range allPoints {
			o := orderCase{side: c.side, refused: true, before: c.before, p: p, win: []string{"s<" + c.op + ">"}}
			if during, after, differ := o.differs(t); differ {
				t.Errorf("%v\nit went\n%sand just after the scan\n%s", o, during, after)
			}
		}
	}
	// The refusal is over once the client commanded 70: the task's 50 goes out
	// with that scan's push, the same value it was once refused at.
	h := &windowHook{}
	p := windowPoint{logic: true, always: true}
	r := newOutInstRigWith(t, p.opt(h), false, "", "D.SP := 50.0;")
	refuse(t, r)
	r.put(t, "D.SP", 70.0)
	r.Scan()
	n := r.drv.count()
	p.in(t, h, r.clk, r.Scan, func() {
		r.clk.during(t, func() { _ = r.ScanTask("side") }, func() { orderOps["import SP=70"](r.Tags()) })
	})
	if got := r.drv.since(n, "D.SP"); len(got) != 1 || got[0] != 50.0 {
		t.Errorf("the push carried %v, want the task's 50", got)
	}
}

// As while the driver takes the push, when no push follows and the next scan, or a run, ends the window:
// a write that lands between its two steps.
func TestWriteWhileAWindowWithoutAPushEnds(t *testing.T) {
	for _, gap := range []string{"client SP=90", "host SP=90", "force SP=77"} {
		store, driver := 90.0, 90.0
		if gap == "force SP=77" {
			store, driver = 77, 70 // a force of a both: member is no command
		}
		r := newOutInstRig(t, true, "")
		r.clk.during(t, func() { _ = r.prog.Run(r.tags) }, func() { r.put(t, "D.SP", 70.0) })
		if !r.tags.closePush() {
			t.Fatal("setup: the write was not held back")
		}
		orderOps[gap](r.Tags())
		r.tags.commandHeldBack()
		for range 3 {
			r.Scan()
		}
		if got, _ := r.Tags().ReadPath("D.SP"); got != store || r.drv.last(t)["D.SP"] != driver {
			t.Errorf("%s: the store has %v and the driver %v, want %v and %v", gap, got, r.drv.last(t)["D.SP"], store, driver)
		}
	}
}

// Random orders, each against the same order just after the scan. A failure
// prints the shortest order it could find. Left out are imports that name a
// both: member (a known difference, which no shipped import can make), forces
// of a to: member (one both set and released in the window shows the driver the
// value before it), and orders where the tasks alone already end otherwise:
// between two tasks the last commit wins, and the side task's is last after
// the scan.
func TestRandomOrdersEqualJustAfterTheScan(t *testing.T) {
	mains := []string{"", "D.Ref := 5.0;", "IF D.SP > 60.0 THEN D.SP := 60.0; END_IF;", "D.SP := 50.0;", "IF D.Ref > 100.5 THEN D.Ref := 1.0; END_IF;"}
	sides := []string{"D.Ref := 9.0;", "D.SP := 9.0;", "D.SP := 50.0; D.Ref := 9.0;", "IF D.Ref > 50.0 THEN D.Ref := 50.0; END_IF;", "D.Reset := FALSE;"}
	var names []string
	for name := range orderOps {
		if !slices.Contains([]string{"force Ref=33", "release Ref", "global SP=90"}, name) && !strings.HasPrefix(name, "import SP") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	rng := rand.New(rand.NewSource(1947))
	ops := func(n int) (out []string) {
		for range n {
			op := names[rng.Intn(len(names))]
			switch rng.Intn(8) {
			case 0:
				op = "s"
			case 1:
				op = "s<" + op + ">"
			}
			out = append(out, op)
		}
		return out
	}
	tasksOnly := func(ops []string) (out []string) {
		for _, op := range ops {
			if op[:1] == "s" {
				out = append(out, "s")
			}
		}
		return out
	}
	for range 1200 {
		c := orderCase{main: mains[rng.Intn(len(mains))], side: sides[rng.Intn(len(sides))], refused: rng.Intn(2) == 0,
			p: allPoints[rng.Intn(len(allPoints))], win: ops(1 + rng.Intn(4)), gap: ops(rng.Intn(3))}
		if _, _, differ := c.differs(t); !differ {
			continue
		}
		alone := c
		alone.win, alone.gap = tasksOnly(c.win), tasksOnly(c.gap)
		if _, _, differ := alone.differs(t); differ {
			continue
		}
		for _, list := range []*[]string{&c.win, &c.gap} {
			for i := 0; i < len(*list); {
				was := *list
				if *list = slices.Delete(slices.Clone(was), i, i+1); func() bool { _, _, differ := c.differs(t); return differ }() {
					i = 0
				} else {
					*list = was
					i++
				}
			}
		}
		during, after, _ := c.differs(t)
		t.Fatalf("%v\nit went\n%sand just after the scan\n%s", c, during, after)
	}
}
