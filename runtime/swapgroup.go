package runtime

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Group swaps (#1661): one online edit of several programs at once, all
// or nothing. A history activation swaps every program to one commit, a
// restart replays the online edits it kept, and a standby replays its old
// leader's at a takeover; each is one group. A single program's edit (Swap,
// SwapWarm) is a group of one.
//
// The global block instance rules hold for the set of programs as it will
// run after the swap, not program by program against the others as they
// run now. So one activation may move an instance's call from one program
// to another, and may change the layout of a block an instance holds,
// provided every program that binds the instance is in the group and
// compiles the block alike. The stored instance then restarts at its
// declaration (as a local instance of an edited block does): its layout
// changes in the same step as every program that reads it, so no scan
// ever reads it by a layout it was not stored in.
//
// Order: the group compiles outside every lock but swapMu, checks, then
// takes each edited program's lock (task order), then the store's, and
// installs. A scan holds its program's lock and then the store's, the
// same order.

// GroupReport is what a group swap did, or a preview's would do.
type GroupReport struct {
	// Tasks is each edited task's report, by task name.
	Tasks map[string]SwapReport `json:"tasks"`
	// InstanceResets are the global block instances the swap restarts at
	// their declarations, sorted.
	InstanceResets []string `json:"instanceResets,omitempty"`
}

// TaskError is a group swap's refusal of one task's source: it does not
// compile (Compile), or it breaks a rule as that task's edit.
type TaskError struct {
	Task    string
	Compile bool
	Err     error
}

func (e *TaskError) Error() string { return "task " + e.Task + ": " + e.Err.Error() }
func (e *TaskError) Unwrap() error { return e.Err }

// SwapWarmGroup warm-swaps the programs of the tasks sources names (the
// main task is MainTaskName) to their sources as one step, as SwapWarm
// swaps one. All or nothing: every source compiles and the global block
// instance rules hold for the programs as they will run, or no program
// changes and the error says why (a *TaskError names the task when one
// source is at fault). On success the report has one SwapReport per task,
// and the global instances the swap restarts at their declarations.
func (r *Runtime) SwapWarmGroup(sources map[string]string) (GroupReport, error) {
	return r.swapGroup(sources, true, false)
}

// PreviewWarmGroup is what SwapWarmGroup(sources) would do, done to
// nothing: the same compiles, checks and refusals, and the report it would
// return.
func (r *Runtime) PreviewWarmGroup(sources map[string]string) (GroupReport, error) {
	return r.swapGroup(sources, true, true)
}

// groupOf is a program's own group of one: Swap, SwapWarm and PreviewWarm
// of a program a runtime runs.
func (r *Runtime) groupOf(task string, p *Program) func(src string, warm, dry bool) (SwapReport, error) {
	return func(src string, warm, dry bool) (SwapReport, error) {
		rep, err := r.swapGroup(map[string]string{task: src}, warm, dry)
		if err != nil {
			var te *TaskError
			if errors.As(err, &te) && te.Task == task {
				err = te.Err // a program's own edit: no task to name
			}
			if !dry && !errors.Is(err, ErrSwitching) {
				p.noteErr(err)
			}
			return SwapReport{}, err
		}
		out := rep.Tasks[task]
		out.InstanceResets = rep.InstanceResets
		return out, nil
	}
}

// groupMark, when a measurement sets it (swapgroup_stall_test.go), is
// called as a group swap starts to take its programs' locks (0), once it
// holds them (1) and once it has let them go (2): how long the edited
// tasks could not scan.
var groupMark func(stage int)

// groupEdit is one task's compiled source in a group.
type groupEdit struct {
	task string
	p    *Program
	edit
}

// instMigration is a global instance a group restarts at its
// declaration, as block def.
type instMigration struct {
	name string // the tag, as the store spells it
	def  *ir.FBDef
	decl ir.Value
	// What the install puts in, made before it takes the locks: the
	// store's new instance, the new seed and the tag's type.
	live *ir.FBInstance
	seed ir.Value
	typ  *ir.Type
}

func (r *Runtime) swapGroup(sources map[string]string, warm, dry bool) (GroupReport, error) {
	return r.swapGroupAs(sources, warm, dry, false)
}

// swapGroupAs is swapGroup; replay puts back edits this controller (or its
// pair) already took, at a restart or a takeover: they are not checked
// again for reads of no tag, which hangs on what the store holds, and the
// store may not hold it yet.
func (r *Runtime) swapGroupAs(sources map[string]string, warm, dry, replay bool) (GroupReport, error) {
	if src, ok := sources[""]; ok {
		// Main's empty name, as TaskProgram("") reads it.
		if _, dup := sources[MainTaskName]; dup {
			return GroupReport{}, fmt.Errorf("task %s given twice (as %q and %q)", MainTaskName, "", MainTaskName)
		}
		sources = maps.Clone(sources)
		delete(sources, "")
		sources[MainTaskName] = src
	}
	r.swapMu.Lock()
	defer r.swapMu.Unlock()
	var edits []groupEdit
	for _, np := range r.namedPrograms() {
		src, ok := sources[np.name]
		if !ok {
			continue
		}
		e, err := np.prog.compileEdit(src)
		if err != nil {
			return GroupReport{}, &TaskError{Task: np.name, Compile: true, Err: err}
		}
		edits = append(edits, groupEdit{task: np.name, p: np.prog, edit: e})
	}
	if len(edits) != len(sources) {
		for task := range sources {
			if r.TaskProgram(task) == nil {
				return GroupReport{}, fmt.Errorf("no task %s", task)
			}
		}
	}
	if !replay {
		if err := r.checkReadsAreTags(edits); err != nil {
			return GroupReport{}, err
		}
	}
	migs, err := r.checkGroup(edits)
	if err != nil {
		return GroupReport{}, err
	}
	rep := GroupReport{Tasks: make(map[string]SwapReport, len(edits))}
	for i, m := range migs {
		rep.InstanceResets = append(rep.InstanceResets, m.name)
		if !dry {
			// Outside every lock: the install only puts them in.
			migs[i].live = ir.CloneValue(m.decl).FB
			migs[i].seed = m.decl
			migs[i].typ = &ir.Type{Kind: ir.TypeFB, FB: m.def}
		}
	}

	if dry {
		// A preview changes nothing, so it stops one task at a time, each
		// for its own resets (and a switchover refuses it, as the edit).
		for _, e := range edits {
			e.p.mu.Lock()
			err := e.p.switchingLocked()
			sr := SwapReport{Hash: sourceHash(e.src)}
			if err == nil && warm {
				sr.Resets = e.p.resetsLocked(e.edit)
			}
			e.p.mu.Unlock()
			if err != nil {
				return GroupReport{}, err
			}
			rep.Tasks[e.task] = sr
		}
		return rep, nil
	}

	// Every edited program's lock, in task order, then the store's: no
	// scan of any of them runs while the instances and programs change.
	if groupMark != nil {
		groupMark(0)
		defer groupMark(2) // deferred first: runs after the unlocks
	}
	if !mutRuntime("retain_records_half_group") {
		r.installMu.Lock()
		defer r.installMu.Unlock()
	}
	for i, e := range edits {
		e.p.mu.Lock()
		if err := e.p.switchingLocked(); err != nil {
			for _, d := range edits[:i+1] {
				d.p.mu.Unlock()
			}
			return GroupReport{}, err
		}
	}
	if groupMark != nil {
		groupMark(1)
	}
	defer func() {
		for _, e := range edits {
			e.p.mu.Unlock()
		}
	}()
	if mutRuntime("group_install_unlocked") {
		// The mutant: each program goes in under its own lock alone,
		// after the instances changed, scans running in between.
		for _, e := range edits {
			e.p.mu.Unlock()
		}
		defer func() {
			for _, e := range edits {
				e.p.mu.Lock()
			}
		}()
	}
	if len(migs) > 0 && !mutRuntime("group_instance_not_migrated") {
		r.tags.mu.Lock()
		for _, m := range migs {
			key := ir.NameKey(m.name)
			if r.tags.types[key] != nil && !mutRuntime("group_instance_type_kept") {
				r.tags.types[key] = m.typ
			}
			r.tags.adoptInstLocked(m.name, m.live)
			if !mutRuntime("group_instance_seed_kept") {
				r.instSeeds[m.name] = m.seed
			}
		}
		r.tags.mu.Unlock()
	}
	for _, e := range edits {
		if mutRuntime("group_install_unlocked") {
			time.Sleep(time.Millisecond)
			e.p.mu.Lock()
			rep.Tasks[e.task] = SwapReport{Hash: sourceHash(e.src), Resets: e.p.installLocked(e.edit, warm)}
			e.p.mu.Unlock()
			continue
		}
		rep.Tasks[e.task] = SwapReport{Hash: sourceHash(e.src), Resets: e.p.installLocked(e.edit, warm)}
	}
	return rep, nil
}

// groupBinder is one program of the set as it will run.
type groupBinder struct {
	task, pou string
	prog      *ir.Program
	// stage is the program's expr: members, compiled with its blocks: a
	// member may read a global instance's pins, by the program's layout.
	stage  *exprStage
	edited bool
}

// def is the block b binds the global name as: its program's, else its
// expr: members', nil when neither binds it. by names which, for a
// refusal ("program Main", "the expr: members of program Main").
func (b *groupBinder) def(name string) (def *ir.FBDef, by string) {
	if d := boundDef(b.prog, name); d != nil {
		return d, "program " + b.pou
	}
	if b.stage != nil && len(b.stage.units) > 0 && !mutRuntime("group_expr_binding_unchecked") {
		if d := boundDef(b.stage.units[0], name); d != nil {
			return d, "the expr: members of program " + b.pou
		}
	}
	return nil, ""
}

// checkGroup checks the global block instance rules over the programs as
// they will run once edits are in, and returns the instances whose block
// layout the group changes. The caller holds swapMu, so no program
// changes under it.
func (r *Runtime) checkGroup(edits []groupEdit) ([]instMigration, error) {
	var set []groupBinder
	for _, np := range r.namedPrograms() {
		b := groupBinder{task: np.name}
		for _, e := range edits {
			if e.p == np.prog {
				b.prog, b.pou, b.stage, b.edited = e.prog, POUOf(e.src), e.stage, true
			}
		}
		if !b.edited {
			np.prog.mu.Lock()
			b.prog, b.pou = np.prog.prog, POUOf(np.prog.source)
			if np.prog.ex != nil {
				b.stage = np.prog.ex.stage
			}
			np.prog.mu.Unlock()
		}
		set = append(set, b)
	}

	// One caller per instance.
	callers := map[string]groupBinder{}
	for _, b := range set {
		for _, name := range sortedCalls(b.prog) {
			k := ir.NameKey(name)
			prev, ok := callers[k]
			if !ok || mutRuntime("group_second_caller_allowed") {
				callers[k] = b
				continue
			}
			switch {
			case !prev.edited:
				return nil, &TaskError{Task: b.task, Err: fmt.Errorf("global block instance %s is called by program %s (task %s); a global instance has one caller — "+
					"read its outputs here instead of calling it", name, prev.pou, prev.task)}
			case !b.edited:
				return nil, &TaskError{Task: prev.task, Err: fmt.Errorf("global block instance %s is called by program %s (task %s); a global instance has one caller — "+
					"read its outputs here instead of calling it", name, b.pou, b.task)}
			default:
				return nil, fmt.Errorf("global block instance %s is called by program %s (task %s) and program %s (task %s) — "+
					"a global instance has one caller; call it from one program and read its outputs in the other",
					name, prev.pou, prev.task, b.pou, b.task)
			}
		}
	}

	// Every program that binds an instance compiles its block alike; one
	// laid out otherwise than the stored instance restarts it.
	r.tags.mu.RLock()
	names := make([]string, 0, len(r.instSeeds))
	stored := map[string]*ir.FBDef{}
	for name := range r.instSeeds {
		if tv, _, ok := r.tags.lookupLocked(name); ok && tv.isInst() {
			names = append(names, name)
			stored[name] = tv.instDef()
		}
	}
	r.tags.mu.RUnlock()
	sort.Strings(names)
	var migs []instMigration
	for _, name := range names {
		var first groupBinder
		var def *ir.FBDef
		for i := range set {
			b := set[i]
			d, by := b.def(name)
			if d == nil {
				continue
			}
			b.pou = by
			if def == nil {
				first, def = b, d
				continue
			}
			if !ir.SameBlockLayout(def, d) {
				return nil, layoutSplit(name, def, &first, &b)
			}
		}
		if def == nil || ir.SameBlockLayout(def, stored[name]) {
			continue
		}
		if c, ok := callers[ir.NameKey(name)]; ok {
			def, _ = c.def(name) // the store keeps the caller's compile
		}
		if !ir.SameName(def.Name, stored[name].Name) {
			return nil, fmt.Errorf("the global instance %s holds block %s, and the edit binds it as block %s; an online edit does not change the block an instance holds — deploy the change instead",
				name, stored[name].Name, def.Name)
		}
		if r.coord != nil && !mutRuntime("group_pair_layout_allowed") {
			return nil, fmt.Errorf("on a redundant pair, a block layout change needs a deploy: the edit changes block %s, which the global instance %s holds (#1661)",
				def.Name, name)
		}
		decl, err := instDeclaration(def, r.instInits[ir.NameKey(name)])
		if err != nil {
			return nil, fmt.Errorf("the edit changes block %s, and tag %s's init: does not fit it: %w — change the init: and deploy", def.Name, name, err)
		}
		migs = append(migs, instMigration{name: name, def: def, decl: decl})
	}
	return migs, nil
}

// boundDef is the block prog binds the global name as (by any case,
// anywhere in the program, its blocks' VAR_EXTERNALs included), nil when
// it does not bind it as a block.
func boundDef(prog *ir.Program, name string) *ir.FBDef {
	for n, t := range prog.GlobalsDeep() {
		if ir.SameName(n, name) && t != nil && t.Kind == ir.TypeFB && t.FB != nil {
			return t.FB
		}
	}
	return nil
}

// layoutSplit is the refusal of a set in which two programs bind one
// instance as blocks laid out differently. When one of them is not in the
// edit, the fix is an edit of both at once.
func layoutSplit(name string, def *ir.FBDef, a, b *groupBinder) error {
	if a.edited && b.edited {
		return fmt.Errorf("tag %s holds block %s, which task %s and task %s compile differently in this edit — "+
			"every program that binds it must compile the block alike", name, def.Name, a.task, b.task)
	}
	edited, other := a, b
	if !a.edited {
		edited, other = b, a
	}
	return &TaskError{Task: edited.task, Err: fmt.Errorf("the edit changes block %s, which the global instance %s holds, and %s (task %s) binds it as the block it runs now — "+
		"edit every program that binds %s in one step (activate a commit that changes them all) or deploy the change instead",
		def.Name, name, other.pou, other.task, name)}
}

// instDeclaration is a global instance of def as its tag declares it:
// the block's own initial values, then the tag's init: (its inputs and
// outputs by name), as New seeds it.
func instDeclaration(def *ir.FBDef, init any) (ir.Value, error) {
	t := &ir.Type{Kind: ir.TypeFB, FB: def}
	if init == nil {
		return ir.Zero(t), nil
	}
	return ir.SeedFromInit(t, init)
}

// replayEdits swaps in the online edits a retain store kept, by task, as
// one cold group: a restart's, or a takeover's. Every edit compiles and
// keeps the global instance rules with the others, or none goes in and
// the error names why.
func (r *Runtime) replayEdits(sources map[string]string) error {
	if len(sources) == 0 {
		return nil
	}
	if mutRuntime("replay_one_by_one") {
		// The mutant: each edit alone, in task-name order.
		var errs []error
		for _, task := range slices.Sorted(maps.Keys(sources)) {
			if _, err := r.swapGroupAs(map[string]string{task: sources[task]}, false, false, true); err != nil {
				errs = append(errs, fmt.Errorf("retained program for task %q: %w", task, err))
			}
		}
		return errors.Join(errs...)
	}
	if _, err := r.swapGroupAs(sources, false, false, true); err != nil {
		var te *TaskError
		if errors.As(err, &te) {
			return fmt.Errorf("retained program for task %q: %w; no retained edit was applied", te.Task, te.Err)
		}
		return fmt.Errorf("retained programs (tasks %s): %w; no retained edit was applied", strings.Join(slices.Sorted(maps.Keys(sources)), ", "), err)
	}
	return nil
}
