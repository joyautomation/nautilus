// quality.go implements per-tag quality reporting: which of a Sparkplug
// binding's tag values is worth believing right now, and why. It satisfies
// io.QualityReporter, so the runtime picks it up automatically and the
// server puts the non-Good entries on every frame — see io/quality.go for
// the four-value enum and the wire contract.
//
// Data bindings (d.inputs) and writable ones carry a verdict. A written tag
// shows what this host asked for, so it is Good only while the node reports
// that same value (outputs.go). Everything else the driver hands the runtime
// stays Good (never appears in the map):
//
//   - a struct wiring both: leaf (Binding.Command): the runtime holds its
//     command in flight and then shows the node's value, so its member's
//     quality is the delivery's.
//   - the synthesized companions (__Online, __Outages, __LastBirthMs,
//     __Rebirth) — they ARE the driver's own liveness signal in tag form
//     (__Online IS what Stale would otherwise be telling you), so putting a
//     quality verdict on top of them would be quality about quality. They live in
//     d.synthInputs/d.synthOutputs, never in d.inputs, so they are excluded
//     the same way. So is a written tag's __ReportedGood, for the same
//     reason; its __Reported holds the node's value and has its verdict.
//
// OWNED BY: this file. Reads d.nodes/d.values (B2's state.go) and
// d.inputs/d.manifest (B1's mapping.go/manifest.go) but writes neither —
// Quality is read-only with respect to driver state.
package host

import nio "github.com/joyautomation/nautilus/io"

// Quality reports, for every binding whose value is not currently
// trustworthy, why. Bindings that are Good are omitted — the "non-Good
// only" contract io.QualityReporter documents — so a fleet where every edge
// node is birthed and current answers with an empty (nil) map.
//
// The verdict, per binding:
//
//   - NO value has ever been delivered for this binding's nautilus tag
//     (nothing under its name in d.values) → NotConnected. This is the
//     "node has never birthed since manifest load" case, and it is also
//     what a binding gets whose metric a birth simply never carries: the
//     driver has no way to distinguish "hasn't happened yet" from "this
//     metric is not actually part of what the node sends" (the latter is
//     logged at the birth, see checkBirthLocked), so both read the same to
//     an HMI: there is nothing here to show.
//   - a value EXISTS, but its source is not currently online: the node
//     died (NDEATH), the host lost its broker connection (brokerLostLocked
//     takes every node offline), the node has gone quiet longer than StaleAfter
//     (sweepStale), or — for a device-scoped metric — just that device
//     died (DDEATH) while the node itself stayed up → Stale. The value is
//     real, it is just old.
//   - a value exists and its source is online → Good (omitted), unless
//     the edge said otherwise (Quality, below).
//
// And, over a live link, Bad with the last value held: the metric (or one
// of its template members) arrived as a type or value the tag cannot hold,
// or the last birth did not carry it (typecheck.go).
//
// Then, over a live link only (a dead source is Stale whatever its metrics
// last said), the edge's own word, kept in d.said by the state machine:
//
//   - the metric's latest message carried it is_null, or carried one of
//     its template members null (the edge has no value for it: its own
//     read failed) → Bad, the last value held, until a real value arrives
//     for each (#941). A failed read on a live link, as for modbus and eip.
//   - a metric or member carried a Quality property (#1458 slice 14,
//     sparkplug.QualityOf): what it says. A member's word rolls up into its
//     binding's (one never read, in a value that has the rest, as Bad),
//     or, for a binding with MemberQuality (a struct wiring fill), is
//     reported under the member's own path whatever the link, for the
//     runtime to fold with the binding's (the worse of the two).
//
// Built under d.mu from the state state.go already maintains — no extra
// bookkeeping, no scan-loop cost. Called off the scan loop (the runtime's
// broadcast tick, GET /api/state), so it takes d.mu itself rather than
// assuming the caller already holds it.
func (d *Driver) Quality() map[string]nio.Quality {
	wants := d.wants() // takes wmu, which never nests with d.mu
	d.mu.Lock()
	defer d.mu.Unlock()

	var out map[string]nio.Quality
	set := func(name string, q nio.Quality) {
		if out == nil {
			out = make(map[string]nio.Quality)
		}
		out[name] = q
	}
	for _, b := range d.inputs {
		q, _ := d.bindingQualityLocked(b)
		own := d.said[b.Name]
		if b.MemberQuality && !mut("members_rolled_up") {
			// Each member under its own path, whatever the link: the
			// runtime takes the worse of it and the binding's.
			for path, mq := range own {
				if path != "" {
					set(b.Name+"."+path, mq)
				}
			}
			// A member that did not fit is Bad, over the edge's last
			// word on it.
			for path := range d.misfits[b.Name] {
				if path != "" {
					set(b.Name+"."+path, nio.Bad)
				}
			}
		}
		if q == nio.Good {
			q = d.saidQualityLocked(b)
		}
		if q != nio.Good {
			set(b.Name, q)
		}
	}
	for name, b := range d.byName {
		if b.Command {
			continue // a both: leaf: its runtime member carries the verdict
		}
		if q := d.outputQualityLocked(name, b, wants); q != nio.Good {
			set(name, q)
		}
	}
	for _, b := range d.reported {
		if _, q, _ := d.reportLocked(b); q != nio.Good && !mut("reported_unjudged") {
			set(b.ReportedTagName(), q)
		}
	}
	return out
}

// saidQualityLocked is a delivered binding's verdict over a live link: the
// edge's own word (#941, #1458 slice 14) and what the manifest says against
// what the node sends. A dead source is Stale whatever its metrics last
// said, and one never delivered NotConnected, so neither gets here. Caller
// holds d.mu.
func (d *Driver) saidQualityLocked(b Binding) nio.Quality {
	own := d.said[b.Name]
	q := own[""]
	for path, mq := range own {
		switch {
		case path == "", b.MemberQuality && !mut("members_rolled_up"):
		case mq == nio.NotConnected:
			// One member never read, in a value that has the rest: the
			// value is not all a reading.
			q = worst(q, nio.Bad)
		default:
			q = worst(q, mq)
		}
	}
	// A value the tag cannot hold, or a birth without the metric.
	for path := range d.misfits[b.Name] {
		if path == "" || !b.MemberQuality || mut("members_rolled_up") {
			q = worst(q, nio.Bad)
		}
	}
	if d.absent[b.Name] {
		q = worst(q, nio.Bad)
	}
	return q
}

// worst is the less trustworthy of two qualities, in the runtime's order:
// Good, Substituted, Stale, NotConnected, Bad (and anything else, which is
// never better than Bad).
func worst(a, b nio.Quality) nio.Quality {
	rank := func(q nio.Quality) int {
		switch q {
		case nio.Good:
			return 0
		case nio.Substituted:
			return 1
		case nio.Stale:
			return 2
		case nio.NotConnected:
			return 3
		}
		return 4
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

// bindingQualityLocked is one data binding's verdict; ok is false for Good,
// which the caller omits. Caller holds d.mu.
func (d *Driver) bindingQualityLocked(b Binding) (nio.Quality, bool) {
	if _, delivered := d.values[b.Name]; !delivered {
		return nio.NotConnected, true
	}
	ns, known := d.nodes[nodeKey{Group: d.manifest.Group, EdgeNode: b.Node}]
	if !known || !ns.online || ns.stale {
		// !known should not happen — a delivered value implies the message
		// that delivered it created ns first (nodeLocked) — but a value
		// with no state behind it is closer to Stale (something was once
		// true, nothing is tracking it now) than to Good.
		return nio.Stale, true
	}
	if !ns.seqPrimed || ns.aliasMiss {
		// Online, but waiting for a birth: an unfilled sequence gap
		// unprimed the node, so its data is dropped until the next NBIRTH,
		// or it sent an alias the birth never defined. The last values
		// may be frozen, so they are not Good. With rebirth requests on
		// the wait is one round trip; with rebirth-requests: false it
		// lasts until a birth someone else asks for.
		return nio.Stale, true
	}
	if b.Device != "" {
		if dev, ok := ns.devices[b.Device]; ok && !dev.online {
			return nio.Stale, true // DDEATH on just this device
		}
	}
	return nio.Good, false
}

// Driver satisfies io.QualityReporter now that io/quality.go (ported from
// st-struct-pins) defines the interface on this branch. Unlike
// ReadInputsInto's io.BatchReader note in driver.go, this assertion is safe
// to state directly: nio.QualityReporter is real here, not merely shaped
// like something that lives on another branch.
var _ nio.QualityReporter = (*Driver)(nil)
