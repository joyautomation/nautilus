// rearm.go: an operator who writes a driver output the value it already
// holds is asking for it again. Pressing STOP a second time must put a STOP
// on the wire: the first may never have arrived (it expired while the site
// was dark) or the device may have moved off it since. The store keeps a
// write that changes nothing as no change, so the runtime has the driver
// forget what it last sent of the tag (io.OutputForgetter) before the next
// push, and the driver sends the value again.
//
// Only a write through the front door re-arms (Tags.Write / WriteAs: the
// API and the HMI, OPC UA, a Sparkplug edge's NCMD). A program that assigns
// the same value every scan, a Go host's Set or SetPath, and a parameter
// import that finds a value unchanged never do. A driver without the seam
// sees one more push of what it holds, which it sends nothing for.
//
// A re-arm is for the value written, not for the tag. The push forgets a
// re-armed output only when it hands the value the write asked for again,
// and drops the re-arm otherwise. The push can hand another value: a write
// held back from the push window (heldBack, outside.go) leaves the scan's
// value in it, and a program that assigns the output overrides the write.
// The driver then goes on from what it last sent, and the operator's value,
// where it stays in the store, goes out as a change. Forgetting there would
// send again a value nobody asked for again: a Run = TRUE the controller
// has dropped, written ahead of the STOP that was pressed twice.
//
// A re-arm waits for a push that runs: one made while a takeover hold or
// a first pass holds the outputs back goes out at the release, as a
// changed write does. A standby's scan, a step-down and a takeover drop
// them (dropRearms), so a promotion never replays a press from before it.

package runtime

import (
	"reflect"
	"slices"
	"strings"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// rearms are the outputs front-door writes asked for again since the last
// push, each with the value the write asked for, as the push hands it (ir
// for a compound, else plain). seq is what the mutant rearm_per_write keeps
// instead: one entry per write.
type rearms struct {
	vals map[string]any
	seq  []string
}

// rearmLocked notes what a front-door write to path that changed nothing
// asks for again: the output tag, when the write named an elementary one
// whole, or the struct wiring to: members the write reached. A write to a
// member of a struct output, or to an array output, re-arms nothing: the
// driver would send the whole value again, over parts the device may have
// moved since (and a partial list names only some of them). For the same
// reason a list written to a to: array member re-arms none of its elements
// (rearmPaths). A both: member
// has its own rule (markWrittenLocked), and an event: member commands on a
// change only. Caller holds t.mu.
func (t *Tags) rearmLocked(key, path string, v any) {
	if mutRuntime("rearm_nothing") {
		return
	}
	if tv, _, ok := t.lookupLocked(key); ok && tv.out {
		_, segs := ir.SplitAddress(path)
		cur := tv.value()
		if _, merge := v.(map[string]any); len(segs) == 0 && !merge && !compound(cur.Kind) || mutRuntime("rearm_whole_struct") {
			t.addRearmLocked(key, pushForm(cur))
		}
		return
	}
	in, under := t.leavesUnderLocked(path, rearmPaths(v))
	if in == nil {
		return
	}
	tv, _, ok := t.lookupLocked(in.name)
	if !ok {
		return
	}
	for i := range in.push {
		if l := &in.push[i]; !l.both && !l.event && l.written && under(l) {
			if cur, ok := valueAt(tv.v, l.idx); ok {
				t.addRearmLocked(l.key, pushForm(cur))
			}
		}
	}
}

// rearmPaths is writtenPaths without the paths a list is written at: a
// list stands for every element under it, and a partial one ([null, 2])
// names only some, so a list re-arms no element (as an array output is not
// re-armed). An element written by its own path ("D1.Arr[1]") re-arms.
func rearmPaths(v any) []string {
	all := writtenPaths(v)
	if mutRuntime("rearm_whole_list") {
		return all
	}
	keep := all[:0:0]
	for _, p := range all {
		if _, list := valueAtPath(v, p).([]any); !list {
			keep = append(keep, p)
		}
	}
	return keep
}

// valueAtPath is what v, a written value, holds at p, a writtenPaths path.
func valueAtPath(v any, p string) any {
	if p == "" {
		return v
	}
	for _, k := range strings.Split(p, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// compound reports whether a value of kind k crosses the driver seam whole,
// as an ir.Value.
func compound(k ir.TypeKind) bool {
	return k == ir.TypeStruct || k == ir.TypeArray || k == ir.TypeFB
}

// pushForm is v as a push hands it (readMany, instancePush).
func pushForm(v ir.Value) any {
	if v.Kind == ir.TypeStruct || v.Kind == ir.TypeArray {
		return v
	}
	return plain(v)
}

// addRearmLocked asks the next push to forget name if it hands val. A later
// write's value replaces an earlier one. Caller holds t.mu.
func (t *Tags) addRearmLocked(name string, val any) {
	if t.rearm.vals == nil {
		t.rearm.vals = map[string]any{}
	}
	t.rearm.vals[name] = val
	if mutRuntime("rearm_per_write") {
		t.rearm.seq = append(t.rearm.seq, name)
	}
}

// takeForgets returns, and clears, the both: leaves the last instancePush
// handed as new commands, which the driver forgets before this push, and
// the outputs front-door writes asked for again, which spend decides on
// once the push has its values. Nothing is allocated when both are empty.
func (t *Tags) takeForgets() (keys []string, re rearms) {
	t.mu.Lock()
	defer t.mu.Unlock()
	keys = t.newCmds
	t.newCmds = nil
	if len(t.rearm.vals) > 0 {
		re = t.rearm
		t.rearm = rearms{}
	}
	return keys, re
}

// any reports whether a front-door write asked for something again, so the
// push must run even if nothing moved.
func (re rearms) any() bool { return len(re.vals) > 0 }

// spend returns the outputs the driver is to forget before it is handed
// out: those out carries at the value their write asked for, in name order.
// The others are dropped (rearm.go's header).
func (re rearms) spend(out nio.Values) []string {
	if len(re.vals) == 0 {
		return nil
	}
	var keys []string
	if mutRuntime("rearm_per_write") {
		keys = re.seq
	} else {
		for k := range re.vals {
			keys = append(keys, k)
		}
		slices.Sort(keys)
	}
	forget := keys[:0:0]
	for _, k := range keys {
		if got, ok := out[k]; ok && (samePushed(got, re.vals[k]) || mutRuntime("rearm_any_value")) {
			forget = append(forget, k)
		}
	}
	return forget
}

// samePushed compares two values in pushForm.
func samePushed(a, b any) bool {
	av, aok := a.(ir.Value)
	bv, bok := b.(ir.Value)
	if aok || bok {
		return aok && bok && sameValue(&av, &bv)
	}
	return reflect.DeepEqual(a, b)
}

// dropRearms forgets the outputs asked for again, for a push that will not
// happen: a standby's. A promotion never replays a press made before it.
func (t *Tags) dropRearms() {
	if mutRuntime("rearm_kept_on_standby") {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rearm = rearms{}
}
