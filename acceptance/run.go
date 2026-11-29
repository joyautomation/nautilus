package acceptance

// Running a suite. Each test gets a FRESH resource — recompiled, reseeded,
// on a clock stopped at Epoch — so tests cannot leak state into each other
// and can be read in any order.
//
// The fixture is never restated. It comes from the manifest that deploys,
// so a retuned gain or a renamed tag cannot drift away from what the tests
// verify: there is only one declaration of it.

import (
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
)

// Result is one test's outcome.
type Result struct {
	Suite  string `json:"suite"`
	Name   string `json:"name"`
	Line   int    `json:"line"`
	Passed bool   `json:"passed"`
	// Skipped: the test is switched off by `skip:` and did not run; it is
	// not Passed. SkipExpired is set instead when the skip ran out and the
	// test ran (the day it held through). See skip.go.
	Skipped     bool          `json:"skipped,omitempty"`
	SkipReason  string        `json:"skipReason,omitempty"`
	SkipUntil   string        `json:"skipUntil,omitempty"`
	SkipExpired string        `json:"skipExpired,omitempty"`
	Elapsed     time.Duration `json:"-"` // virtual time the test covered
	Scans       int           `json:"scans"`
	Failure     *Failure      `json:"failure,omitempty"`
}

// Failure says what went wrong, where, and — for anything time-dependent —
// what the process was actually doing when it did.
type Failure struct {
	Step int `json:"step"` // 1-based; the top-level step, as ever
	// StepPath is the dotted position inside groups ("3.2"), empty for a
	// top-level step. Repeat says which iteration of each enclosing
	// `repeat:` failed ("7 of 24", outermost first), empty outside one.
	StepPath string `json:"stepPath,omitempty"`
	Repeat   string `json:"repeat,omitempty"`
	// Line is the assertion that broke: the tag key (or ST expression)
	// inside `expect:` / `always:`, or the `alarms:` key. It is where an
	// editor anchors the failure.
	Line int `json:"line"`
	// StepLine is the first line of the step that failed, which is what a
	// person scanning the log reads "step 3" against.
	StepLine int           `json:"stepLine,omitempty"`
	At       time.Duration `json:"-"`
	AtMs     float64       `json:"atMs"`
	Reason   string        `json:"reason"`
	Detail   string        `json:"detail,omitempty"`
	Trace    []TraceTag    `json:"trace,omitempty"`
}

// TraceTag is one tag's trajectory over the failing step: the answer to
// "what did it actually do", which is the only question worth asking when
// a settling or delay assertion fails.
type TraceTag struct {
	Name   string    `json:"name"`
	Unit   string    `json:"unit,omitempty"`
	Desc   string    `json:"desc,omitempty"`
	At     []float64 `json:"atMs"`
	Values []string  `json:"values"`
}

// TB is the slice of *testing.T the Go tier needs. Kept as an interface so
// this package — which the CLI links — never imports testing.
type TB interface {
	Helper()
	Errorf(format string, args ...any)
	Logf(format string, args ...any)
}

// Run executes every suite under fsys against opts and reports failures to
// tb. This is the Go tier's entry point:
//
//	func TestAcceptance(t *testing.T) {
//	    proj, _ := project.Load(os.DirFS("."), "")
//	    acceptance.Run(t, os.DirFS("."), proj.Runtime,
//	        acceptance.WithAlarms(proj.AlarmEngine))
//	}
//
// The Options are variadic and last, so a call written before any of them
// existed still compiles and behaves identically.
func Run(tb TB, fsys fs.FS, opts runtime.Options, o ...Option) {
	tb.Helper()
	results, err := RunDir(fsys, opts, o...)
	if err != nil {
		tb.Errorf("acceptance: %v", err)
		return
	}
	for _, r := range results {
		if r.Skipped {
			tb.Logf("SKIP %s: %s", r.Name, r.SkipReason)
			continue
		}
		if r.Passed {
			tb.Logf("ok   %s (%s, %d scans)", r.Name, r.Elapsed, r.Scans)
			continue
		}
		tb.Errorf("FAIL %s\n%s", r.Name, indent(FormatFailure(r), "     "))
	}
}

// RunDir discovers and runs every `*_test.yaml` under fsys.
func RunDir(fsys fs.FS, opts runtime.Options, o ...Option) ([]Result, error) {
	paths, err := DiscoverSuites(fsys)
	if err != nil {
		return nil, err
	}
	var out []Result
	for _, p := range paths {
		suite, err := LoadSuite(fsys, p)
		if err != nil {
			return nil, err
		}
		rs, err := RunSuite(suite, opts, o...)
		if err != nil {
			return nil, err
		}
		out = append(out, rs...)
	}
	return out, nil
}

// RunSuite runs one loaded suite.
func RunSuite(s *Suite, opts runtime.Options, o ...Option) ([]Result, error) {
	cfg := collect(o)
	out := make([]Result, 0, len(s.Tests))
	for _, t := range s.Tests {
		if sk := skipResult(s, t, cfg); sk != nil {
			out = append(out, *sk)
			continue
		}
		r, err := runTest(s, t, opts, cfg)
		if err != nil {
			return nil, err
		}
		noteExpired(s, t, cfg, &r)
		out = append(out, r)
	}
	return out, nil
}

// testRun is one test's world: its own runtime, driver, and clock.
type testRun struct {
	rt     *runtime.Runtime
	sch    *Scheduler
	drv    *nio.Memory
	dev    DeviceDriver // the virtual devices, when the suite runs against them
	libs   []string
	tol    float64
	inputs map[string]bool // tags the driver produces — `given` routes there
	known  map[string]bool
	types  map[string]string // tag name → declared UDT, for field-level `given`
	meta   map[string]runtime.TagMeta
	preds  map[string]*predicate
	// alarms is this test's OWN engine — built fresh like the runtime, so
	// an acknowledgement in one test cannot leak into the next. Nil when
	// the project declares no alarms.
	alarms *alarm.Engine
	// substitutes are the manifest's `substitutes:` rules, by address
	// (WithSubstitutes).
	substitutes []SubstituteRule
}

func runTest(s *Suite, t *Test, opts runtime.Options, cfg runOptions) (Result, error) {
	res := Result{Suite: s.Path, Name: t.Name, Line: t.Line}

	// A stub driver, always — whatever the manifest configures. Tests never
	// open a socket, so a project bound to real hardware is fully testable
	// on a laptop with nothing on the network.
	o := opts
	drv := nio.NewMemory()
	o.Driver = drv

	// A suite that asks for the virtual devices gets them in place of the
	// stub: still no socket, but the project's own drivers' bindings are
	// answered through each device's register map or address space.
	var dev DeviceDriver
	clk := NewClock()
	if s.Devices {
		if cfg.devices == nil {
			return res, fmt.Errorf("%s: devices: true, but the project has no virtual devices (devices: in nautilus.yaml, or virtual-devices.yaml)", s.Path)
		}
		var err error
		if dev, err = cfg.devices(clk); err != nil {
			return res, fmt.Errorf("%s: devices: %w", s.Path, err)
		}
		o.Driver = dev
	}
	o.Clock = clk
	rt, err := runtime.New(o)
	if err != nil {
		return res, fmt.Errorf("%s: compile: %w", s.Path, err)
	}
	// With the stub driver the test is the device: an instance's from: and
	// both: members hold what the test gives them (their zero until then),
	// as a plain input holds its seed, so an expr: member reading them is
	// computed from the first scan (#1458 slice 8b). Virtual devices deliver
	// for themselves.
	if dev == nil {
		for _, d := range o.Tags {
			if d.Instance != nil {
				rt.Tags().Given(d.Name, []string{""})
			}
		}
	}
	sch := NewScheduler(rt, clk)
	r := &testRun{
		rt: rt, sch: sch, drv: drv, dev: dev, libs: o.Libraries,
		tol:    firstNonZero(deref(t.Tolerance), s.Tolerance),
		inputs: inputSet(o),
		known:  knownTags(o),
		types:  declaredTypes(o),
		// From the runtime, not the Options: role-declared tags carry their
		// unit and description in TagDef, and only New() merges those into
		// the flat meta map a trace reads.
		meta:  rt.Meta(),
		preds: map[string]*predicate{},
	}
	r.substitutes = cfg.substitutes
	// The alarm engine registers itself on the runtime's post-scan hook,
	// so it evaluates in lockstep with the scans the scheduler drives —
	// which is what makes an on-delay walk exactly with `advance:`.
	if cfg.alarms != nil {
		if r.alarms, err = cfg.alarms(rt); err != nil {
			return res, fmt.Errorf("%s: alarms: %w", s.Path, err)
		}
	}

	suspend := t.Suspend
	if suspend == nil {
		suspend = s.Suspend
	}
	if err := sch.Suspend(suspend...); err != nil {
		return res, fmt.Errorf("%s: test %q: %w", s.Path, t.Name, err)
	}

	if err := r.apply(t.Given); err != nil {
		return res, fmt.Errorf("%s:%d: test %q: %w", s.Path, t.Line, t.Name, err)
	}

	steps, err := t.steps()
	if err != nil {
		return res, err
	}
	_, err = walkSteps(steps, func(sr stepRun) (bool, error) {
		st := sr.Step
		fail, err := r.runStep(st)
		if err != nil {
			return true, fmt.Errorf("%s:%d: test %q: %w", s.Path, st.Line, t.Name, err)
		}
		// A protocol fault is the reason, ahead of whatever expectation
		// it made fail: the project asked a device for something the
		// device does not have.
		if fail == nil {
			fail = r.deviceFault(st.Line)
		} else if df := r.deviceFault(st.Line); df != nil {
			fail = df
		}
		if fail != nil {
			fail.Step, fail.StepPath, fail.Repeat = sr.Index, sr.Path, sr.Repeat
			fail.StepLine = st.Line
			if fail.Line == 0 {
				fail.Line = st.Line
			}
			fail.AtMs = float64(fail.At) / float64(time.Millisecond)
			res.Failure = fail
			res.Elapsed, res.Scans = sch.Elapsed(), sch.ScanCount(runtime.MainTaskName)
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return res, err
	}
	if res.Failure != nil {
		return res, nil
	}

	// The assertion nobody has to write: a scan that faulted fails the test
	// that ran it.
	if n, last := sch.LogicErrors(); n > 0 {
		res.Failure = &Failure{
			At:     sch.Elapsed(),
			AtMs:   float64(sch.Elapsed()) / float64(time.Millisecond),
			Reason: fmt.Sprintf("%d logic error(s) during the run", n),
			Detail: last,
		}
		res.Elapsed, res.Scans = sch.Elapsed(), sch.ScanCount(runtime.MainTaskName)
		return res, nil
	}

	res.Passed = true
	res.Elapsed, res.Scans = sch.Elapsed(), sch.ScanCount(runtime.MainTaskName)
	return res, nil
}

// plant applies a step's `plant:` writes to the virtual devices, in name
// order.
func (r *testRun) plant(writes map[string]any) error {
	if len(writes) == 0 {
		return nil
	}
	pw, ok := r.dev.(PlantWriter)
	if r.dev == nil || !ok {
		return fmt.Errorf("plant: writes the virtual devices' plant, which needs devices: true at the top of the file")
	}
	names := make([]string, 0, len(writes))
	for k := range writes {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if err := pw.SetPlant(k, writes[k]); err != nil {
			return fmt.Errorf("plant: %s: %w", k, err)
		}
	}
	return nil
}

// deviceFault is a failure for the protocol faults the virtual devices saw,
// nil when there were none (or the suite has no devices).
func (r *testRun) deviceFault(line int) *Failure {
	if r.dev == nil {
		return nil
	}
	err := r.dev.Err()
	if err == nil {
		return nil
	}
	return &Failure{
		At:     r.sch.Elapsed(),
		Line:   line,
		Reason: "virtual devices: the project's drivers asked for something the devices do not answer",
		Detail: err.Error(),
	}
}

// runStep applies the step's writes, spends its virtual time, and checks
// what must hold. A nil Failure means it passed.
func (r *testRun) runStep(st *Step) (*Failure, error) {
	if err := r.apply(st.Given); err != nil {
		return nil, err
	}
	if err := r.forces(st); err != nil {
		return nil, err
	}
	if err := r.substitute(st); err != nil {
		return nil, err
	}
	if err := r.plant(st.Plant); err != nil {
		return nil, err
	}
	// The operator verbs land with `given:`, before the step spends its
	// time: an ack is an input to the step, the same way a tag write is.
	if st.Ack != nil {
		if err := r.ack(st.Ack); err != nil {
			return nil, err
		}
	}
	if st.Shelve != nil {
		if err := r.shelve(st.Shelve); err != nil {
			return nil, err
		}
	}
	if st.Unshelve != nil {
		if err := r.unshelve(st.Unshelve); err != nil {
			return nil, err
		}
	}

	tr := r.newTracer(st)
	var alwaysFail *Failure
	var alwaysErr error

	r.sch.OnTick = func() {
		tr.sample(r.sch.Elapsed())
		if st.Always == nil || alwaysFail != nil || alwaysErr != nil {
			return
		}
		ok, detail, line, err := r.check(st.Always)
		if err != nil {
			alwaysErr = err
			return
		}
		if !ok {
			alwaysFail = &Failure{
				Line:   line,
				At:     r.sch.Elapsed(),
				Reason: "invariant broke",
				Detail: detail,
			}
		}
	}
	defer func() { r.sch.OnTick = nil }()

	tr.sample(r.sch.Elapsed())

	switch {
	case st.Until != nil:
		var perr error
		ok, _ := r.sch.AdvanceUntil(st.Until.get(), st.Hold.get(), func() bool {
			if perr != nil {
				return false
			}
			held, _, _, err := r.check(st.Expect)
			if err != nil {
				perr = err
			}
			return held
		})
		if perr != nil {
			return nil, perr
		}
		if alwaysErr != nil {
			return nil, alwaysErr
		}
		if alwaysFail != nil {
			alwaysFail.Trace = tr.result()
			return alwaysFail, nil
		}
		if !ok {
			_, detail, line, err := r.check(st.Expect)
			if err != nil {
				return nil, err
			}
			reason := fmt.Sprintf("never held within %s", st.Until.get())
			if st.Hold.get() > 0 {
				reason = fmt.Sprintf("never held for %s within %s", st.Hold.get(), st.Until.get())
			}
			return &Failure{Line: line, At: r.sch.Elapsed(), Reason: reason, Detail: detail, Trace: tr.result()}, nil
		}
	case st.Advance != nil:
		r.sch.Advance(st.Advance.get())
	case st.Scans != nil:
		if err := r.sch.Scans(*st.Scans); err != nil {
			return nil, err
		}
	}

	if alwaysErr != nil {
		return nil, alwaysErr
	}
	if alwaysFail != nil {
		alwaysFail.Trace = tr.result()
		return alwaysFail, nil
	}
	if st.Until == nil && st.Expect != nil {
		ok, detail, line, err := r.check(st.Expect)
		if err != nil {
			return nil, err
		}
		if !ok {
			return &Failure{
				Line: line,
				At:   r.sch.Elapsed(), Reason: "expectation failed",
				Detail: detail, Trace: tr.result(),
			}, nil
		}
	}
	if st.Alarms != nil {
		ok, detail, err := r.checkAlarms(st.Alarms)
		if err != nil {
			return nil, err
		}
		if !ok {
			return &Failure{
				Line: st.AlarmsLine,
				At:   r.sch.Elapsed(), Reason: "alarm expectation failed",
				Detail: detail, Trace: tr.result(),
			}, nil
		}
	}
	return nil, nil
}

// check evaluates every term; the first that fails renders the detail and
// names its source line.
func (r *testRun) check(e *Expect) (ok bool, detail string, line int, err error) {
	if e == nil {
		return true, "", 0, nil
	}
	for _, term := range e.Terms {
		if term.Expr != "" {
			p, err := r.predicate(term.Expr)
			if err != nil {
				return false, "", 0, err
			}
			ok, err := p.eval(r.rt)
			if err != nil {
				return false, "", 0, err
			}
			if !ok {
				return false, fmt.Sprintf("%s   is false", term.Expr), e.line(term), nil
			}
			continue
		}
		got, err := r.value(term.Tag)
		if err != nil {
			return false, "", 0, err
		}
		ok, want := term.Matcher.match(got, r.tol)
		if !ok {
			return false, fmt.Sprintf("%s = %s, want %s", term.Tag, show(got), want), e.line(term), nil
		}
	}
	return true, "", 0, nil
}

// predicate compiles an ST expression once and reuses it — an `until` loop
// evaluates it on every tick.
func (r *testRun) predicate(expr string) (*predicate, error) {
	if p, ok := r.preds[expr]; ok {
		return p, nil
	}
	p, err := compilePredicate(r.rt, r.libs, expr)
	if err != nil {
		return nil, err
	}
	r.preds[expr] = p
	return p, nil
}

// value resolves a name to a stored value. A dotted name is ambiguous once
// tags can be UDTs — `P101.Speed` is a field, `main.err` is a task local —
// so the order is fixed and tag-first:
//
//  1. an exact tag name (a tag literally called "A.B" wins; unambiguous)
//  2. <tag>.<field>… when the head names a tag holding a struct
//  3. <task>.<local> when the head names a task
//  4. otherwise an error listing BOTH namespaces, since the writer cannot
//     tell from the name alone which one they meant to reach
//
// Tags come first because they are the manifest's namespace and the thing a
// test is usually about; a task local is the more specialized reach.
func (r *testRun) value(name string) (ir.Value, error) {
	if v, err := r.rt.Tags().ReadGlobal(name); err == nil {
		return v, nil
	}
	head, rest, dotted := cutHead(name)
	if !dotted {
		return ir.Value{}, fmt.Errorf("no tag %q in this project", name)
	}
	if root, err := r.rt.Tags().ReadGlobal(head); err == nil {
		// The walk itself is Tags.ReadPath now — the same promotion the
		// design brief asks for, so a test, the alarm engine and the API
		// resolve a member path identically. ReadPath only needs true/false
		// (an HTTP handler has no prose to show a caller), but a test
		// author staring at a typo needs to know WHICH segment failed and
		// what the struct actually has — fieldMissErr redoes that one walk
		// purely to build the message, only on the (rare, already-failed)
		// error path.
		// The member comes back as the ir.Value it is, with its declared
		// kind: ReadPath's plain Go value would turn a TIME into an INT and
		// an enumeration into its number, so `P.Hold: T#8h` never compared
		// as a TIME (#498).
		if v, _, err := ir.FieldAt(root, r.rt.Tags().TypeOf(head), ir.PathSegments(rest), head); err == nil {
			return v, nil
		}
		if v, ok := r.rt.Tags().ReadPath(name); ok {
			return irValue(v)
		}
		if strings.Contains(rest, "[") {
			// An indexed path: the shared walker's message names the
			// segment and, for an index, the declared bounds.
			_, _, err := ir.FieldAt(root, r.rt.Tags().TypeOf(head), ir.PathSegments(rest), head)
			if err != nil {
				return ir.Value{}, err
			}
		}
		return ir.Value{}, fieldMissErr(root, head, rest)
	}
	if prog := r.rt.TaskProgram(head); prog != nil {
		v, _, ok := ir.Lookup(prog.Locals(), rest)
		if !ok {
			return ir.Value{}, fmt.Errorf("task %s has no local %q", head, rest)
		}
		return irValue(v)
	}
	return ir.Value{}, fmt.Errorf("no tag or task %q in this project (tags: %s; tasks: %s)",
		head, strings.Join(sortedKeys(anyMap(r.known)), ", "), strings.Join(r.rt.TaskNames(), ", "))
}

// fieldMissErr reconstructs the reason a dotted path did not resolve via
// Tags.ReadPath, for a test-writer-friendly message: which segment failed,
// and what the struct at that point actually has. path may be several
// segments deep ("Motor.Drive.Speed"); each step reports what it could not
// find and what was available, because a wrong field name in a test is
// otherwise indistinguishable from a wrong value.
func fieldMissErr(v ir.Value, sofar, path string) error {
	for path != "" {
		var field string
		field, path, _ = strings.Cut(path, ".")
		if v.Kind != ir.TypeStruct || v.Struct == nil {
			return fmt.Errorf("%s is not a struct, so it has no field %q", sofar, field)
		}
		i, ok := v.Struct.FieldOf(field)
		if !ok || i >= len(v.Fld) {
			return fmt.Errorf("%s has no field %q (%s has: %s)",
				sofar, field, v.Struct.Name, strings.Join(fieldNames(v.Struct), ", "))
		}
		v, sofar = v.Fld[i], sofar+"."+field
	}
	// Unreachable in practice: ReadPath already walked this exact path and
	// found nothing wrong, so this branch has nothing to report.
	return fmt.Errorf("%s: could not resolve", sofar)
}

func fieldNames(sd *ir.StructDef) []string {
	out := make([]string, 0, len(sd.Fields))
	for _, f := range sd.Fields {
		out = append(out, f.Name)
	}
	return out
}

func anyMap(m map[string]bool) map[string]any {
	out := make(map[string]any, len(m))
	for k := range m {
		out[k] = nil
	}
	return out
}

// apply writes the step's given values, routing each by the role the
// manifest already declared: a driver-fed input goes to the input image,
// where the next scan picks it up exactly as the field would; everything
// else goes straight to the tag store.
//
// Dotted field writes are gathered per root tag rather than applied one at a
// time: see applyFields for why a single map's fields must compose onto one
// base value instead of each re-reading the store independently.
// forces applies a step's `unforce:` then its `force:` — the force table
// the controller itself keeps (runtime/force.go), so a test holds a tag
// exactly the way an operator commissioning the plant would.
func (r *testRun) forces(st *Step) error {
	if u := st.Unforce; u != nil {
		if u.All {
			r.rt.Tags().UnforceAll()
		}
		for _, name := range u.Names {
			if !r.rt.Tags().Unforce(name) {
				return fmt.Errorf("unforce: %s is not forced", name)
			}
		}
	}
	for _, name := range sortedKeys(st.Force) {
		v, err := r.coerce(name, st.Force[name])
		if err != nil {
			return fmt.Errorf("force: %w", err)
		}
		if err := r.rt.Tags().ForceLenient(name, v); err != nil {
			return fmt.Errorf("force: %w", err)
		}
	}
	return nil
}

func (r *testRun) apply(given map[string]any) error {
	fieldEdits := map[string]map[string]any{} // root tag → path → raw
	for _, key := range sortedKeys(given) {
		name := r.canonName(key)
		if !r.known[name] {
			// A dotted name may address one field of a UDT tag. Resolution
			// order matches `expect` (value()): whole tag first, then field.
			if head, path, dotted := cutHead(name); dotted && r.known[head] {
				if fieldEdits[head] == nil {
					fieldEdits[head] = map[string]any{}
				}
				fieldEdits[head][path] = given[key]
				continue
			}
			return fmt.Errorf("given: no tag %q in this project", key)
		}
		// A mapping for a struct tag is its members: it goes through the
		// same per-field path as dotted names, so each leaf converts by its
		// declared type and the members it does not name keep their values.
		// It used to reach Tags.Set as a Go map, which the store cannot
		// hold, and the whole write vanished without an error (#498).
		if m, isMap := given[key].(map[string]any); isMap && r.isStruct(name) {
			if fieldEdits[name] == nil {
				fieldEdits[name] = map[string]any{}
			}
			flattenMembers("", m, fieldEdits[name])
			continue
		}
		v, err := r.coerce(name, given[key])
		if err != nil {
			return fmt.Errorf("given: %w", err)
		}
		if r.inputs[name] && r.dev != nil {
			return fmt.Errorf("given: %s is delivered by a virtual device; set what the process model drives instead", name)
		}
		if r.inputs[name] {
			if err := r.drv.WriteOutputs(nio.Values{name: v}); err != nil {
				return err
			}
			continue
		}
		r.rt.Tags().Set(name, v)
	}
	// Every root tag's field edits are applied — and written — as one unit,
	// after the whole-tag writes above. Map iteration order is undefined, so
	// the root tags are visited in sorted order for a deterministic result
	// when a test (wrongly, but harmlessly now) gives both a whole tag and
	// one of its fields in the same map.
	tags := make([]string, 0, len(fieldEdits))
	for tag := range fieldEdits {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		if err := r.applyFields(tag, fieldEdits[tag]); err != nil {
			return fmt.Errorf("given: %w", err)
		}
	}
	return nil
}

// applyFields sets every field a single `given:` map addressed on one struct
// tag: read the current value ONCE, replace every field on that one copy,
// write the whole tag back ONCE — the tag store and the driver image both
// hold whole tags, so a partial write is not possible.
//
// Applying edits one at a time here used to be a trap: each call re-read
// the tag store as its base, but an INPUT tag's `given` writes land in the
// driver's image, not the tag store — nothing promotes it there before the
// next scan. So `{X.HH: true, X.H: true}` in one map raced: both reads saw
// the same stale (usually zero-of-type) base, and the driver's last write
// replaced the whole tag, silently discarding every edit but one. Gathering
// every field for a tag before reading the base — and writing only once —
// makes them compose regardless of routing or map iteration order.
//
// The base value's other wrinkle: a typed INPUT is deliberately unseeded by
// the runtime, so on the first `given` there is nothing to modify. The
// harness materialises zero-of-type for that case and production does not:
// a test that never delivers a value fails its own `expect`, so the
// loud-fault argument that keeps inputs unseeded does not apply here. It
// happens lazily, only for a tag a test actually addresses by field, so no
// test that does not use this feature changes behaviour.
func (r *testRun) applyFields(tag string, edits map[string]any) error {
	rootT := r.rt.Tags().TypeOf(tag)
	base, err := r.rt.Tags().ReadGlobal(tag)
	if err != nil {
		typeName, typed := r.types[tag]
		if !typed {
			return fmt.Errorf("%s has no value yet and no declared type, so its "+
				"field cannot be set — give the whole tag instead", tag)
		}
		t, ok := r.rt.Types()[typeName]
		if !ok {
			return fmt.Errorf("%s is declared as %s, which this project does not declare", tag, typeName)
		}
		base, rootT = ir.Zero(t), t
	}
	paths := make([]string, 0, len(edits))
	for path := range edits {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		// ir.SetFieldTyped is the shared dotted-write primitive: the same
		// read-modify-write the HTTP API's member writes use (Tags.SetPath),
		// so a `given:` path and an operator's POST resolve, coerce and fail
		// identically — an enum member by name at any depth (#247), an
		// array element by its declared index.
		segs := ir.PathSegments(path)
		v, err := literalFor(base, rootT, segs, edits[path], tag+"."+path)
		if err != nil {
			return err
		}
		updated, err := ir.SetFieldTyped(base, rootT, segs, v, tag)
		if err != nil {
			return err
		}
		base = updated
	}
	if r.inputs[tag] && r.dev != nil {
		return fmt.Errorf("given: %s is delivered by a virtual device; set what the process model drives instead", tag)
	}
	if r.inputs[tag] {
		return r.drv.WriteOutputs(nio.Values{tag: base})
	}
	r.rt.Tags().Set(tag, base)
	return nil
}

// declaredTypes maps tag name → declared UDT name, for the tags that have one.
func declaredTypes(o runtime.Options) map[string]string {
	m := map[string]string{}
	for _, d := range o.Tags {
		if d.Type != "" {
			m[d.Name] = d.Type
		}
	}
	return m
}

// coerce keeps a write in the tag's own type: YAML has one number kind, the
// tag store distinguishes DINT from REAL, and silently retyping a tag
// mid-test would be a nasty way to lose an afternoon.
//
// A tag with a declared scalar type converts by the rule its `init:` seeds
// with (ir.ScalarFromLiteral), so `HiLevelDelay: T#8h` is eight hours on a
// TIME tag, as it is in the manifest, and not the STRING "T#8h" that made
// a TON with that preset time out on the first scan (F-07). A value that
// does not convert is the test's error, naming the tag. An untyped tag
// keeps the looser rule below: it has no declared type to hold the value to.
func (r *testRun) coerce(name string, v any) (any, error) {
	t := r.rt.Tags().TypeOf(name)
	if t == nil {
		t = r.memberType(name) // force: P.Hold: T#8h (#498)
	}
	if t != nil && t.Kind != ir.TypeStruct && t.Kind != ir.TypeArray && t.Kind != ir.TypeFB {
		if _, isMap := v.(map[string]any); !isMap {
			cv, err := ir.ScalarFromLiteral(t, v, name)
			if err != nil {
				return nil, err
			}
			return cv, nil
		}
	}
	return r.coerceUntyped(name, v), nil
}

// memberType is the declared type of a dotted member path ("P.Hold",
// "R.Steps[2].Mode"), nil when name is not one or the walk has no type.
func (r *testRun) memberType(name string) *ir.Type {
	head, rest, dotted := cutHead(name)
	if !dotted {
		return nil
	}
	root, err := r.rt.Tags().ReadGlobal(head)
	if err != nil {
		return nil
	}
	_, t, err := ir.FieldAt(root, r.rt.Tags().TypeOf(head), ir.PathSegments(rest), head)
	if err != nil {
		return nil
	}
	return t
}

// isStruct reports whether name is a struct tag: declared as one, or
// holding one.
func (r *testRun) isStruct(name string) bool {
	if t := r.rt.Tags().TypeOf(name); t != nil {
		return t.Kind == ir.TypeStruct
	}
	if _, typed := r.types[name]; typed {
		return true
	}
	v, err := r.rt.Tags().ReadGlobal(name)
	return err == nil && v.Kind == ir.TypeStruct
}

// flattenMembers turns a nested member mapping into dotted paths: {Speed:
// 3, Drive: {Hold: T#1s}} → Speed, Drive.Hold. A list stays one value for
// its array member, which ir.SetFieldTyped merges element by element.
func flattenMembers(prefix string, m map[string]any, out map[string]any) {
	for k, v := range m {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if sub, isMap := v.(map[string]any); isMap {
			flattenMembers(p, sub, out)
			continue
		}
		out[p] = v
	}
}

// literalFor converts a member's written value by the rule its declared
// type's init: seeds with (ir.ScalarFromLiteral), as a whole scalar tag's
// given: does: T#1s on a TIME member, an enumeration member by name. A
// member with no scalar declared type, or a mapping or list, is left to
// ir.SetFieldTyped.
func literalFor(base ir.Value, rootT *ir.Type, segs []string, v any, where string) (any, error) {
	switch v.(type) {
	case map[string]any, []any:
		return v, nil
	}
	_, t, err := ir.FieldAt(base, rootT, segs, where)
	if err != nil || t == nil {
		return v, nil // SetFieldTyped reports a bad path in its own words
	}
	switch t.Kind {
	case ir.TypeStruct, ir.TypeArray, ir.TypeFB:
		return v, nil
	}
	return ir.ScalarFromLiteral(t, v, where)
}

// coerceUntyped converts by the kind the tag already holds, when it holds
// one: the rule for a tag no program or manifest gives a type.
func (r *testRun) coerceUntyped(name string, v any) any {
	cur, err := r.rt.Tags().ReadGlobal(name)
	if err == nil {
		switch cur.Kind {
		case ir.TypeReal:
			if f, ok := toFloat(v); ok {
				return f
			}
		case ir.TypeInt, ir.TypeTime:
			if f, ok := toFloat(v); ok {
				return int64(f)
			}
		}
	}
	if f, ok := v.(int); ok {
		return float64(f)
	}
	return v
}

// ─── failure traces ────────────────────────────────────────────────────

const traceSamples = 8 // columns in a printed trace

type tracer struct {
	r     *testRun
	names []string
	at    []time.Duration
	vals  [][]ir.Value
	cap   int
}

// newTracer picks the tags a failure would need to explain itself: every
// tag the step asserts on, plus any tag named inside an ST expression.
func (r *testRun) newTracer(st *Step) *tracer {
	seen := map[string]bool{}
	var names []string
	add := func(n string) {
		n = r.canonName(n)
		if n == "" || seen[n] || !r.known[n] {
			return
		}
		seen[n] = true
		names = append(names, n)
	}
	for _, e := range []*Expect{st.Expect, st.Always} {
		if e == nil {
			continue
		}
		for _, term := range e.Terms {
			add(term.Tag)
			for _, id := range identifiers(term.Expr) {
				add(id)
			}
		}
	}
	return &tracer{r: r, names: names, cap: 4096}
}

func (t *tracer) sample(at time.Duration) {
	if len(t.names) == 0 || len(t.at) >= t.cap {
		return
	}
	row := make([]ir.Value, len(t.names))
	for i, n := range t.names {
		v, err := t.r.value(n)
		if err == nil {
			row[i] = v
		}
	}
	t.at = append(t.at, at)
	t.vals = append(t.vals, row)
}

// result downsamples to a handful of evenly spaced columns — enough to see
// the shape of the trajectory, few enough to read in a CI log.
func (t *tracer) result() []TraceTag {
	if len(t.at) == 0 {
		return nil
	}
	idx := pickSamples(len(t.at), traceSamples)
	out := make([]TraceTag, len(t.names))
	for i, n := range t.names {
		tt := TraceTag{Name: n}
		if m, ok := t.r.meta[n]; ok {
			tt.Unit, tt.Desc = m.Unit, m.Desc
		}
		for _, j := range idx {
			tt.At = append(tt.At, float64(t.at[j])/float64(time.Millisecond))
			tt.Values = append(tt.Values, show(t.vals[j][i]))
		}
		out[i] = tt
	}
	return out
}

func pickSamples(n, want int) []int {
	if n <= want {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}
	out := make([]int, want)
	for i := range want {
		out[i] = i * (n - 1) / (want - 1)
	}
	return out
}

var identRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

func identifiers(expr string) []string {
	if expr == "" {
		return nil
	}
	return identRe.FindAllString(expr, -1)
}

// ─── small helpers ─────────────────────────────────────────────────────

func inputSet(o runtime.Options) map[string]bool {
	m := map[string]bool{}
	for _, n := range o.Inputs {
		m[n] = true
	}
	for _, d := range o.Tags {
		if d.Role == runtime.RoleInput {
			m[d.Name] = true
		}
	}
	return m
}

// canonName respells a test's tag reference — a tag, or a tag's member
// path — as the manifest declares the tag. Tag names are IEC identifiers,
// so case-insensitive (#197): `given: {level: 3}` is the tag Level, and the
// driver image and the store are both keyed by that declared spelling. A
// name that matches no tag comes back unchanged for the caller to report.
func (r *testRun) canonName(name string) string {
	if r.known[name] {
		return name
	}
	head, _, dotted := cutHead(name)
	for k := range r.known {
		if strings.EqualFold(k, name) {
			return k
		}
		if dotted && strings.EqualFold(k, head) {
			return k + name[len(head):]
		}
	}
	return name
}

// cutHead splits an address at its first member or index step:
// "P101.Speed" → "P101", "Speed"; "Recipes[2].Mode" → "Recipes",
// "[2].Mode". dotted is false for a bare name.
func cutHead(name string) (head, rest string, dotted bool) {
	i := strings.IndexAny(name, ".[")
	if i < 0 {
		return name, "", false
	}
	return name[:i], strings.TrimPrefix(name[i:], "."), true
}

func knownTags(o runtime.Options) map[string]bool {
	m := map[string]bool{}
	for _, n := range o.Inputs {
		m[n] = true
	}
	for _, n := range o.Outputs {
		m[n] = true
	}
	for n := range o.Seed {
		m[n] = true
	}
	for _, d := range o.Tags {
		m[d.Name] = true
	}
	return m
}

func irValue(v any) (ir.Value, error) {
	switch x := v.(type) {
	case bool:
		return ir.BoolVal(x), nil
	case float64:
		return ir.RealVal(x), nil
	case int:
		return ir.IntVal(int64(x)), nil
	case int64:
		return ir.IntVal(x), nil
	case string:
		return ir.StringVal(x), nil
	case ir.Value:
		return x, nil
	}
	return ir.Value{}, fmt.Errorf("cannot compare a %T", v)
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func deref(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func firstNonZero(vals ...float64) float64 {
	for _, v := range vals {
		if v != 0 {
			return v
		}
	}
	return 0
}

func indent(s, pad string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = pad + l
	}
	return strings.Join(lines, "\n")
}
