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

package runtime

import "github.com/joyautomation/nautilus/lang/ir"

// rearmLocked notes what a front-door write to path that changed nothing
// asks for again: the output tag, when the write named it whole, or the
// struct wiring to: members the write reached. A write to a member of a
// struct output re-arms nothing: the driver would send the whole struct
// again, over members the device may have moved since. A both: member has
// its own rule (markWrittenLocked), and an event: member commands on a
// change only. Caller holds t.mu.
func (t *Tags) rearmLocked(key, path string, v any) {
	if mutRuntime("rearm_nothing") {
		return
	}
	if tv, _, ok := t.lookupLocked(key); ok && tv.out {
		_, segs := ir.SplitAddress(path)
		if _, merge := v.(map[string]any); len(segs) == 0 && !merge || mutRuntime("rearm_whole_struct") {
			t.addRearmLocked(key)
		}
		return
	}
	in, under := t.writtenLeavesLocked(path, v)
	if in == nil {
		return
	}
	for i := range in.push {
		if l := &in.push[i]; !l.both && !l.event && l.written && under(l) {
			t.addRearmLocked(l.key)
		}
	}
}

// addRearmLocked adds name to the outputs the next push re-arms. Caller
// holds t.mu.
func (t *Tags) addRearmLocked(name string) {
	if mutRuntime("rearm_per_write") {
		t.rearmSeq = append(t.rearmSeq, name)
		return
	}
	if t.rearm == nil {
		t.rearm = map[string]struct{}{}
	}
	t.rearm[name] = struct{}{}
}

// takeForgets returns, and clears, the outputs the driver is to forget what
// it last sent of before this push: the both: leaves the last instancePush
// handed as new commands, and the outputs a front-door write asked for
// again. rearmed says there is at least one of the latter, so the push must
// run even if nothing moved. Nothing is allocated when both are empty.
func (t *Tags) takeForgets() (keys []string, rearmed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	keys = t.newCmds
	t.newCmds = nil
	if len(t.rearm) == 0 && len(t.rearmSeq) == 0 {
		return keys, false
	}
	for k := range t.rearm {
		keys = append(keys, k)
	}
	keys = append(keys, t.rearmSeq...)
	clear(t.rearm)
	t.rearmSeq = t.rearmSeq[:0]
	return keys, true
}

// dropRearms forgets the outputs asked for again, for a push that will not
// happen: a standby's. A promotion never replays a press made before it.
func (t *Tags) dropRearms() {
	if mutRuntime("rearm_kept_on_standby") {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	clear(t.rearm)
	t.rearmSeq = t.rearmSeq[:0]
}
