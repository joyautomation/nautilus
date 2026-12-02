package runtime

import (
	"strings"

	nio "github.com/joyautomation/nautilus/io"
)

// Members the source refuses to serve (io.RefusalReporter): a Logix AOI or
// UDT member with External Access None, assembled by the driver as zero
// (#1629). Narrower than a member's Bad quality on purpose — a comms fault
// or an instance member gone Bad is a reading gone wrong, which an alarm
// must keep annunciating on; a refused member never was a reading.

// RefusedRevision moves whenever the driver's refused list does; 0 with a
// driver that refuses nothing or cannot say. Cheap: no allocation.
func (r *Runtime) RefusedRevision() uint64 {
	if rr, ok := r.driver.(nio.RefusalReporter); ok {
		return rr.RefusedRevision()
	}
	return 0
}

// RefusedMembers is the driver's refused member paths, sorted; nil when
// there are none.
func (r *Runtime) RefusedMembers() []string {
	if rr, ok := r.driver.(nio.RefusalReporter); ok {
		return rr.RefusedMembers()
	}
	return nil
}

// RefusedCovering reports the refused member that covers path, if any:
// the path itself or one it lies under ("Pump.Span" covers "Pump.Span",
// "Pump.Span.Hi" and "Pump.Span[0]"). Allocation-free while nothing is
// refused, and while the list stays as it was.
func (r *Runtime) RefusedCovering(path string) (string, bool) {
	rev := r.RefusedRevision()
	if rev == 0 {
		return "", false
	}
	// The list is re-read only when the revision moves: an OPC UA client
	// reading a hundred member nodes costs one copy, not a hundred.
	r.refusedMu.Lock()
	if rev != r.refusedAt {
		r.refusedAt, r.refusedList = rev, r.RefusedMembers()
	}
	list := r.refusedList
	r.refusedMu.Unlock()
	return CoveringRefusal(list, path)
}

// CoveringRefusal is RefusedCovering over a list already in hand: the
// first of members equal to path or that path extends at a member
// boundary ('.' or '['), names compared without regard to case.
func CoveringRefusal(members []string, path string) (string, bool) {
	for _, m := range members {
		if len(m) <= len(path) && strings.EqualFold(m, path[:len(m)]) &&
			(len(m) == len(path) || path[len(m)] == '.' || path[len(m)] == '[') {
			return m, true
		}
	}
	return "", false
}
