package runtime

import (
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
)

// A front-door write of the value a driver output already holds asks for it
// again (rearm.go): the next push has the driver forget what it last sent,
// and hands the value over, so pressing STOP again puts a STOP on the wire.
// Nothing else re-arms: not a program, not a Go host, not an import.

// forgetDriver is a traceDriver that is also an io.OutputForgetter, and logs
// each forget and each push in order. inWindow, when set, runs once inside
// the push window (from OutputsWanted), before the push takes its forgets.
type forgetDriver struct {
	*traceDriver
	lmu      sync.Mutex
	log      []string
	inWindow func()
}

func (d *forgetDriver) ForgetOutput(name string) {
	d.lmu.Lock()
	defer d.lmu.Unlock()
	d.log = append(d.log, "forget "+name)
}

func (d *forgetDriver) WriteOutputs(v nio.Values) error {
	d.lmu.Lock()
	d.log = append(d.log, "push")
	d.lmu.Unlock()
	return d.traceDriver.WriteOutputs(v)
}

func (d *forgetDriver) OutputsWanted() bool {
	if f := d.inWindow; f != nil {
		d.inWindow = nil
		f()
	}
	return false
}

// forgets is the log since the last call, pushes left out unless they
// follow a forget: "forget Q, push".
func (d *forgetDriver) forgets() string {
	d.lmu.Lock()
	defer d.lmu.Unlock()
	var out []string
	for i, e := range d.log {
		if e != "push" || i > 0 && d.log[i-1] != "push" {
			out = append(out, e)
		}
	}
	d.log = nil
	return strings.Join(out, ", ")
}

// leadFlag is a Coordinator a test flips by hand.
type leadFlag struct{ lead atomic.Bool }

func (f *leadFlag) IsLeader() bool { return f.lead.Load() }

func newRearmRig(t testing.TB, body string, opt ...func(*Options)) (*outsideRig, *forgetDriver) {
	t.Helper()
	var fd *forgetDriver
	wrap := func(o *Options) {
		fd = &forgetDriver{traceDriver: o.Driver.(*traceDriver)}
		o.Driver = fd
	}
	r := newOutsideRig(t, body, append([]func(*Options){wrap}, opt...)...)
	for range 3 {
		r.Scan()
	}
	fd.forgets()
	return r, fd
}

func TestAFrontDoorWriteOfTheValueAnOutputHoldsRearmsIt(t *testing.T) {
	for _, c := range []struct {
		name, body string
		write      func(testing.TB, *outsideRig)
		want       string
	}{
		{"a whole output", "IF Cnt = 0 THEN Q := 5; END_IF;", func(t testing.TB, r *outsideRig) { r.put(t, "Q", 5) }, "forget Q, push"},
		{"a BOOL output, pressed five times in a scan", "IF Cnt = 0 THEN Qb := TRUE; END_IF;", func(t testing.TB, r *outsideRig) {
			for range 5 {
				r.put(t, "Qb", true)
			}
		}, "forget Qb, push"},
		{"the value the program assigns every scan", "Q := 5;", func(t testing.TB, r *outsideRig) { r.put(t, "Q", 5) }, "forget Q, push"},
		{"two outputs in one request", "IF Cnt = 0 THEN Q := 5; Qb := TRUE; END_IF;", func(t testing.TB, r *outsideRig) {
			for i, err := range r.Tags().Write([]WriteOp{{Path: "Q", Value: 5}, {Path: "Qb", Value: true}}) {
				if err != nil {
					t.Fatalf("write %d: %v", i, err)
				}
			}
		}, "forget Q, forget Qb, push"},

		// Never a re-arm:
		{"a changed value (an ordinary push)", "IF Cnt = 0 THEN Q := 5; END_IF;", func(t testing.TB, r *outsideRig) { r.put(t, "Q", 7) }, ""},
		{"the program, every scan", "Q := 5;", func(testing.TB, *outsideRig) {}, ""},
		{"a Go host's Set", "IF Cnt = 0 THEN Q := 5; END_IF;", func(_ testing.TB, r *outsideRig) { r.Tags().Set("Q", int64(5)) }, ""},
		{"a Go host's SetPath", "IF Cnt = 0 THEN Q := 5; END_IF;", func(t testing.TB, r *outsideRig) {
			if err := r.Tags().SetPath("Q", 5); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"an import that finds it unchanged", "IF Cnt = 0 THEN Q := 5; END_IF;", func(t testing.TB, r *outsideRig) {
			if o := r.Tags().WriteSet([]WriteOp{{Path: "Q", Value: 5}}, "", false); o[0].Err != nil || !o[0].Unchanged {
				t.Fatalf("import: %+v", o[0])
			}
		}, ""},
		{"a member of a struct output (the whole struct would go again)", "IF Cnt = 0 THEN Qs.X := 5; END_IF;", func(t testing.TB, r *outsideRig) { r.put(t, "Qs.X", 5) }, ""},
		{"a struct output written as an object", "IF Cnt = 0 THEN Qs.X := 5; END_IF;", func(t testing.TB, r *outsideRig) { r.put(t, "Qs", map[string]any{"X": 5}) }, ""},
		{"a tag that is no output", "IF Cnt = 0 THEN Q := 5; SP := 3.0; END_IF;", func(t testing.TB, r *outsideRig) { r.put(t, "SP", 3.0) }, ""},
		{"an array output written whole (the whole array would go again)", "", func(t testing.TB, r *outsideRig) { r.put(t, "Qa", []any{1, 2, 3, 4}) }, ""},
		{"an array output written as a partial list", "", func(t testing.TB, r *outsideRig) { r.put(t, "Qa", []any{nil, 2}) }, ""},
		{"an element of an array output", "", func(t testing.TB, r *outsideRig) { r.put(t, "Qa[2]", 2) }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, fd := newRearmRig(t, c.body, withArrayOutput)
			r.put(t, "Qa", []any{1, 2, 3, 4})
			r.Scan()
			fd.forgets()
			c.write(t, r)
			r.Scan()
			r.Scan()
			if got := fd.forgets(); got != c.want {
				t.Errorf("after the write and two scans the driver saw %q, want %q", got, c.want)
			}
		})
	}
}

// withArrayOutput adds Qa, an ARRAY[1..4] OF DINT output no program writes.
func withArrayOutput(o *Options) {
	o.Tags = append(o.Tags, Typed("Qa", RoleOutput, "ARRAY[1..4] OF DINT"))
}

// A re-arm is for the value written: a push that hands another value does
// not forget (rearm.go). Here the operator writes 7 twice where the driver
// last sent 5. The first write changes the store, the second re-arms; but
// the push carries 5 (held back from the push window, or the program's),
// and a forget there would send 5 again: a Run = TRUE nobody asked for
// again, ahead of the STOP. rearm_any_value turns it red.
func TestARearmGoesOnlyWithTheValueWritten(t *testing.T) {
	check := func(t *testing.T, fd *forgetDriver, key string, want []any) {
		t.Helper()
		if got := fd.forgets(); got != "" {
			t.Errorf("the driver saw %q, want no forget", got)
		}
		if got := fd.values(key); !reflect.DeepEqual(got, want) {
			t.Errorf("%s was handed %v, want %v", key, got, want)
		}
	}
	t.Run("twice in the push window", func(t *testing.T) {
		r, fd := newRearmRig(t, "IF Cnt = 0 THEN Q := 5; END_IF;")
		fd.forget()
		fd.inWindow = func() { r.put(t, "Q", 7); r.put(t, "Q", 7) }
		for range 3 {
			r.Scan()
		}
		if fd.inWindow != nil {
			t.Fatal("setup: the scan never came to the push window")
		}
		check(t, fd, "Q", []any{int64(5), int64(7)})
	})
	t.Run("twice, and the program assigns its own", func(t *testing.T) {
		r, fd := newRearmRig(t, "Q := 5;")
		fd.forget()
		r.put(t, "Q", 7)
		r.put(t, "Q", 7)
		r.Scan()
		r.Scan()
		check(t, fd, "Q", []any{int64(5)})
	})
	t.Run("a to: member twice in the push window", func(t *testing.T) {
		fd := &forgetDriver{traceDriver: &traceDriver{}}
		r, err := New(Options{
			Program:   "PROGRAM Main\nVAR_EXTERNAL D1 : Dev; END_VAR\nEND_PROGRAM",
			Libraries: []string{devLib}, Driver: fd,
			Tags: []TagDef{InstanceTag("D1", "Dev", InstanceDef{Members: map[string]MemberDef{"Cmd": {Kind: MemberTo}}})},
		})
		if err != nil {
			t.Fatal(err)
		}
		r.Scan()
		if err := r.Tags().Write([]WriteOp{{Path: "D1.Cmd", Value: true}})[0]; err != nil {
			t.Fatal(err)
		}
		r.Scan()
		r.Scan()
		fd.forgets()
		fd.forget()
		fd.inWindow = func() {
			for range 2 {
				if err := r.Tags().Write([]WriteOp{{Path: "D1.Cmd", Value: false}})[0]; err != nil {
					t.Error(err)
				}
			}
		}
		for range 3 {
			r.Scan()
		}
		if fd.inWindow != nil {
			t.Fatal("setup: the scan never came to the push window")
		}
		check(t, fd, "D1.Cmd", []any{true, false})
	})
}

// The forget is followed by a push that hands the value over.
func TestARearmedOutputIsHandedOver(t *testing.T) {
	r, fd := newRearmRig(t, "IF Cnt = 0 THEN Q := 5; END_IF;")
	n := len(fd.pushes)
	r.put(t, "Q", 5)
	r.Scan()
	fd.mu.Lock()
	defer fd.mu.Unlock()
	if len(fd.pushes) != n+1 || fd.pushes[n]["Q"] != int64(5) {
		t.Fatalf("pushes after the write: %v, want one carrying Q = 5", fd.pushes[n:])
	}
}

// A write in the push window, after the scan read what moved, still re-arms,
// once: the push hands the value it asked for again (what the output held).
func TestARewriteInThePushWindowRearms(t *testing.T) {
	r, fd := newRearmRig(t, "IF Cnt = 0 THEN Q := 5; END_IF;")
	fd.inWindow = func() { r.put(t, "Q", 5) }
	for range 3 {
		r.Scan()
	}
	if fd.inWindow != nil {
		t.Fatal("setup: the scan never came to the push window")
	}
	if got := fd.forgets(); got != "forget Q, push" {
		t.Fatalf("the driver saw %q, want one forget and its push", got)
	}
}

// A leader that loses the lease before its next push drops what was asked
// for again: a promotion does not replay a press from before it.
func TestAStandbyDropsTheRearms(t *testing.T) {
	lead := &leadFlag{}
	lead.lead.Store(true)
	r, fd := newRearmRig(t, "IF Cnt = 0 THEN Q := 5; END_IF;", func(o *Options) { o.Coordinator = lead })
	r.put(t, "Q", 5)
	lead.lead.Store(false)
	r.Scan()
	lead.lead.Store(true)
	for range 3 {
		r.Scan()
	}
	if got := fd.forgets(); strings.Contains(got, "forget") {
		t.Fatalf("after a standby scan and a promotion the driver saw %q, want no forget", got)
	}
}

// termFlag is a leader whose term a test moves by hand.
type termFlag struct{ term atomic.Uint64 }

func (f *termFlag) IsLeader() bool { return true }
func (f *termFlag) Term() uint64   { return f.term.Load() }

// A lease lost and won again between two scans is a new term, with no
// step-down seen: a press from the earlier term is not replayed either.
func TestANewTermDropsTheRearms(t *testing.T) {
	term := &termFlag{}
	term.term.Store(1)
	r, fd := newRearmRig(t, "IF Cnt = 0 THEN Q := 5; END_IF;", func(o *Options) { o.Coordinator = term })
	r.put(t, "Q", 5)
	term.term.Store(2)
	for range 3 {
		r.Scan()
	}
	if got := fd.forgets(); strings.Contains(got, "forget") {
		t.Fatalf("after a new term the driver saw %q, want no forget", got)
	}
}

// A struct wiring's to: member written again at its value is re-armed under
// its full path, as the push hands it.
func TestAToMemberWrittenAgainIsRearmed(t *testing.T) {
	fd := &forgetDriver{traceDriver: &traceDriver{}}
	r, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL D1 : Dev; END_VAR\nEND_PROGRAM",
		Libraries: []string{devLib}, Driver: fd,
		Tags: []TagDef{InstanceTag("D1", "Dev", InstanceDef{Members: map[string]MemberDef{"Cmd": {Kind: MemberTo}}})},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	put := func(v bool) {
		t.Helper()
		if err := r.Tags().Write([]WriteOp{{Path: "D1.Cmd", Value: v}})[0]; err != nil {
			t.Fatal(err)
		}
		r.Scan()
		r.Scan()
	}
	put(true)
	if got := fd.forgets(); got != "" {
		t.Fatalf("the first write: the driver saw %q, want no forget", got)
	}
	if v := fd.values("D1.Cmd"); !slices.Contains(v, any(true)) {
		t.Fatalf("setup: D1.Cmd was handed %v, want true", v)
	}
	put(true)
	if got := fd.forgets(); got != "forget D1.Cmd, push" {
		t.Fatalf("written again: the driver saw %q, want %q", got, "forget D1.Cmd, push")
	}
	if err := r.Tags().SetPath("D1.Cmd", true); err != nil { // a Go host's write: nothing
		t.Fatal(err)
	}
	r.Scan()
	if got := fd.forgets(); got != "" {
		t.Fatalf("a Go host's write: the driver saw %q", got)
	}
}

// A write to struct wiring to: members re-arms only the leaves it names by
// path: a list names every element under it, and a partial one only some,
// so a list re-arms no element, as an array output is not re-armed
// (rearmPaths). rearm_whole_list turns the list rows red.
func TestAToWriteRearmsOnlyWhatItNames(t *testing.T) {
	for _, c := range []struct {
		name, path string
		value      any
		want       string
	}{
		{"a whole list", "D1.Arr", []any{1, 2, 3}, ""},
		{"a partial list", "D1.Arr", []any{nil, 2}, ""},
		{"a list nested in an object", "D1", map[string]any{"Arr": []any{nil, 2}}, ""},
		{"a list beside a member in one object", "D1", map[string]any{"Arr": []any{nil, 2}, "Cmd": true}, "forget D1.Cmd, push"},
		{"one element by its path", "D1.Arr[1]", 2, "forget D1.Arr[1], push"},
		{"a partial object", "D1.P1", map[string]any{"A": 1}, "forget D1.P1.A, push"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fd := &forgetDriver{traceDriver: &traceDriver{}}
			to := MemberDef{Kind: MemberTo}
			r, err := New(Options{
				Program:   "PROGRAM Main\nVAR_EXTERNAL D1 : Dev; END_VAR\nEND_PROGRAM",
				Libraries: []string{devLib}, Driver: fd,
				Tags: []TagDef{InstanceTag("D1", "Dev", InstanceDef{Members: map[string]MemberDef{"Cmd": to, "Arr": to, "P1": to}})},
			})
			if err != nil {
				t.Fatal(err)
			}
			r.Scan()
			write := func(path string, v any) {
				t.Helper()
				if err := r.Tags().Write([]WriteOp{{Path: path, Value: v}})[0]; err != nil {
					t.Fatalf("write %s: %v", path, err)
				}
				r.Scan()
				r.Scan()
			}
			write("D1", map[string]any{"Cmd": true, "Arr": []any{1, 2, 3}, "P1": map[string]any{"A": 1, "B": 2}})
			if got := fd.forgets(); got != "" {
				t.Fatalf("setup: the first write gave %q, want no forget", got)
			}
			write(c.path, c.value)
			if got := fd.forgets(); got != c.want {
				t.Errorf("written again: the driver saw %q, want %q", got, c.want)
			}
		})
	}
}
