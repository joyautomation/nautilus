// outputs.go: what the edge node has for a writable binding, against what
// this host asked for. A written value is a wish until the node's own birth
// or data reports it, so until then the tag is not Good.

package host

import (
	"strings"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// wants is the value this host's program last handed over for each writable
// tag. Takes wmu alone, which never nests with d.mu.
func (d *Driver) wants() map[string]any {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	out := make(map[string]any, len(d.byName))
	for name := range d.byName {
		if v, ok := d.lastOut[name]; ok {
			out[name] = v
		}
	}
	return out
}

// reportedLocked is the value the node last reported for writable binding b
// and the data binding it came from: b itself, or a member's struct tag. ok
// is false when the node has reported none. Caller holds d.mu.
func (d *Driver) reportedLocked(b Binding) (v ir.Value, from Binding, ok bool) {
	from = b
	if b.Member != "" {
		if from, ok = d.byMetric[metricKey{EdgeNode: b.Node, Device: b.Device, Metric: b.Metric}]; !ok {
			return ir.Value{}, b, false // the manifest binds no tag to read it from
		}
	}
	held, ok := d.values[from.Name]
	if !ok {
		return ir.Value{}, from, false
	}
	if v, ok = irValueOf(held); !ok || b.Member == "" {
		return v, from, ok
	}
	mo := d.members[b.Name]
	if v, ok = memberValue(v, mo.path); ok {
		v = ir.CoerceValue(v, mo.leaf)
	}
	return v, from, ok
}

// outputQualityLocked is a writable binding's verdict: NotConnected until
// the node has reported a value, what a read-only tag on that metric would
// say (Stale offline, Bad for a value it cannot hold), and Stale while the
// value the node reports is not the one the runtime last handed over (wants),
// which is what the tag shows: a command still on its way, lost, refused or
// clamped by the node, a pulse the node has reset, or a restarted host's own
// value, which the baseline rule never sends. Only values are compared, so a
// program that assigns the same value every scan changes nothing. Caller
// holds d.mu.
func (d *Driver) outputQualityLocked(name string, b Binding, wants map[string]any) nio.Quality {
	v, from, ok := d.reportedLocked(b)
	if !ok {
		return nio.NotConnected
	}
	if q, bad := d.bindingQualityLocked(from); bad {
		return q
	}
	q := nio.Good
	if b.Member == "" {
		q = d.saidQualityLocked(from)
	} else {
		q = d.memberSaidLocked(from, strings.Join(d.members[name].path, MemberSep))
	}
	if q != nio.Good {
		return q
	}
	want, handed := irValueOf(wants[name])
	if (!handed || !confirms(v, want)) && !mut("wish_reads_good") {
		return nio.Stale
	}
	return nio.Good
}

// memberSaidLocked is what the node said of one member of a struct tag, and
// of the members it is inside. Caller holds d.mu.
func (d *Driver) memberSaidLocked(from Binding, path string) nio.Quality {
	if d.absent[from.Name] || d.misfitUnder(from.Name, path) {
		return nio.Bad
	}
	q := nio.Good
	for p, mq := range d.said[from.Name] {
		if p == "" || p == path || strings.HasPrefix(path, p+MemberSep) {
			q = worst(q, mq)
		}
	}
	return q
}

// confirms says whether the value the node reports is the one this host asked
// for. They are compared as values, not as messages: a node that already has
// the value need not send it again (report by exception). A REAL counts as
// equal when the report is the nearest float32 to what was asked, which is
// all a Float metric, or a node that keeps its reals in 32 bits, can hold. An
// array is never sent (encodeCommands), so it is not compared.
func confirms(reported, want ir.Value) bool {
	switch {
	case reported.Kind == ir.TypeStruct && want.Kind == ir.TypeStruct:
		if len(reported.Fld) != len(want.Fld) {
			return false
		}
		for i := range reported.Fld {
			if !confirms(reported.Fld[i], want.Fld[i]) {
				return false
			}
		}
		return true
	case reported.Kind == ir.TypeArray && want.Kind == ir.TypeArray:
		return true
	case reported.Kind == ir.TypeReal && want.Kind == ir.TypeInt:
		want = ir.RealVal(float64(want.I))
	case reported.Kind == ir.TypeInt && want.Kind == ir.TypeReal:
		reported = ir.RealVal(float64(reported.I))
	}
	if irEqual(reported, want) {
		return true
	}
	return reported.Kind == ir.TypeReal && want.Kind == ir.TypeReal && reported.F == float64(float32(want.F))
}
