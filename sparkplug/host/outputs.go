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
// tag. A standby has none: it sends nothing, so it vouches for no value, one
// from a leadership it has lost included. Takes wmu alone, which never nests
// with d.mu.
func (d *Driver) wants() map[string]any {
	if !d.isLeader() && !mut("standby_vouches") {
		return nil
	}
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
// is false when the node has reported none, or only part of a struct: the
// rest of the value held is this host's own zeros. Caller holds d.mu.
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
	if v, ok = irValueOf(held); !ok {
		return v, from, false
	}
	got := d.delivered[from.Name]
	if b.Member == "" {
		return v, from, allDelivered(v, "", got) || mut("undelivered_member_counts")
	}
	mo := d.members[b.Name]
	if !got[strings.Join(mo.path, MemberSep)] && !mut("undelivered_member_counts") {
		return ir.Value{}, from, false
	}
	if v, ok = memberValue(v, mo.path); ok {
		v = ir.CoerceValue(v, mo.leaf)
	}
	return v, from, ok
}

// allDelivered says the node has sent every member of v (nested ones too);
// a value that is no struct has none to miss.
func allDelivered(v ir.Value, prefix string, got map[string]bool) bool {
	if v.Kind != ir.TypeStruct || v.Struct == nil {
		return true
	}
	for i, f := range v.Struct.Fields {
		path := prefix + f.Name
		if i < len(v.Fld) && v.Fld[i].Kind == ir.TypeStruct {
			if !allDelivered(v.Fld[i], path+MemberSep, got) {
				return false
			}
		} else if !got[path] {
			return false
		}
	}
	return true
}

// reportLocked is what the node last reported for writable binding b and
// how far it is to be believed: what a read-only tag on the metric would
// say, whatever this host asked for. ok is false (and q NotConnected) when
// there is no such value. Caller holds d.mu.
func (d *Driver) reportLocked(b Binding) (v ir.Value, q nio.Quality, ok bool) {
	v, from, ok := d.reportedLocked(b)
	if !ok {
		return v, nio.NotConnected, false
	}
	if q, bad := d.bindingQualityLocked(from); bad {
		return v, q, true
	}
	if b.Member == "" {
		return v, d.saidQualityLocked(from), true
	}
	return v, d.memberSaidLocked(from, strings.Join(d.members[b.Name].path, MemberSep)), true
}

// UnreadMembers is every written tag bound to a member of a template metric
// that no struct tag binds, with that metric's address: the host sends the
// command and has nowhere to read the member back, so the tag and its
// __Reported companion are NotConnected for good. `naut check` warns of it.
func (d *Driver) UnreadMembers() map[string]string {
	out := map[string]string{}
	for _, b := range d.reported {
		k := metricKey{EdgeNode: b.Node, Device: b.Device, Metric: b.Metric}
		if _, read := d.byMetric[k]; b.Member != "" && !read {
			out[b.Name] = metricPath(k)
		}
	}
	return out
}

// addReportedLocked puts the companions of every written tag into a
// snapshot: what the node reported, and whether that is Good. They are
// worked out at the read, not kept in d.values, because the verdict also
// changes with no message for the metric (a death, a lost broker, a sequence
// gap, a silent node). A tag with no report is left out, so the runtime holds
// what it had, and its flag is FALSE. added is the number of names put in.
// Caller holds d.mu.
func (d *Driver) addReportedLocked(dst nio.Values) (added int) {
	for _, b := range d.reported {
		v, q, ok := d.reportLocked(b)
		if ok {
			dst[b.ReportedTagName()] = plainOrIR(v)
			added++
		}
		dst[b.ReportedGoodTagName()] = q == nio.Good || (ok && mut("reported_good_while_away"))
		added++
	}
	return added
}

// outputQualityLocked is a writable binding's verdict: NotConnected until
// the node has reported a value, what a read-only tag on that metric would
// say (Stale offline, Bad for a value it cannot hold), and Stale while the
// value the node reports is not the one the runtime last handed over (wants),
// which is what the tag shows: a command still on its way, lost, refused or
// clamped by the node, a pulse the node has reset, or a restarted host's own
// value, which the baseline rule never sends. A standby's are all Stale
// (wants). Only values are compared, so a
// program that assigns the same value every scan changes nothing. Caller
// holds d.mu.
func (d *Driver) outputQualityLocked(name string, b Binding, wants map[string]any) nio.Quality {
	v, q, ok := d.reportLocked(b)
	if !ok || q != nio.Good {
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
// all a Float metric, or a node that keeps its reals in 32 bits, can hold.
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
		if len(reported.Arr) != len(want.Arr) {
			return false
		}
		for i := range reported.Arr {
			if !confirms(reported.Arr[i], want.Arr[i]) && !mut("array_not_compared") {
				return false
			}
		}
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
