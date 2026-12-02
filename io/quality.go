package io

import "sort"

// Quality is how much a tag's value is worth believing — the thing every
// real SCADA system carries beside the number and nautilus, until now, did
// not. An HMI without it has to GUESS: the Riverbend WTP screens infer "comms
// bad" from a magic value (-9999, a stuck reading, a NaN), which is a
// heuristic that goes wrong in both directions — a legitimately -9999-scaled
// analog reads as dead, and a genuinely dead node whose last value was
// plausible reads as live. Quality replaces the guess with a fact the driver
// already knows.
//
// The enum is deliberately five values, not OPC-UA's 256. An operator screen
// makes exactly five distinctions: trust it, it's old, it's wrong, there's
// nothing there, and someone put this value here in place of the field's.
// Anything finer belongs in a driver's own status detail
// (server.DriverStatus), not on ten thousand tags.
//
// Every mapping of a Quality (to a JSON token, an OPC UA status, a device
// roll-up, an HMI badge) treats a value it does not know as NOT Good: a
// sixth value added without updating one of them must never read as
// trustworthy. AllQualities lists them, and tests in each mapping range
// over it.
type Quality uint8

const (
	// Good is a current value from a healthy source — the default for every
	// tag nobody says anything about, so a driver that reports no quality at
	// all behaves exactly as it did before quality existed.
	Good Quality = iota
	// Stale is a value that WAS good and is no longer being refreshed: the
	// source went away and this is its last known reading. The number is
	// still worth showing (it is what the plant last was), which is why this
	// is not Bad — an HMI greys it and shows its age rather than blanking it.
	Stale
	// Bad is a value the source itself reports as untrustworthy: a sensor
	// fault, an out-of-range conversion, a protocol-level error status on an
	// otherwise live connection. The connection is fine; this reading is not.
	Bad
	// NotConnected is "there is no value here yet" — a tag whose source has
	// never delivered. A Sparkplug node that has never birthed, a device
	// address that has never answered. Distinct from Stale because there is
	// no last-known value to show, and distinct from Bad because nothing has
	// failed: it simply has not started.
	NotConnected
	// Substituted is a value an operator put in place of the field's while
	// the sensor is bad or wrong (#707): the program runs on it, and it is
	// not the plant's reading. OPC UA's Uncertain_SubstituteValue.
	Substituted
)

// AllQualities is every Quality, Good first, for the exhaustiveness tests
// a mapping keeps.
func AllQualities() []Quality { return []Quality{Good, Stale, Bad, NotConnected, Substituted} }

// String renders a Quality as the token that crosses the HTTP API and lands
// in the HMI kit's `Quality` union type. Lower-camel so it reads as JSON.
func (q Quality) String() string {
	switch q {
	case Good:
		return "good"
	case Stale:
		return "stale"
	case Bad:
		return "bad"
	case NotConnected:
		return "notConnected"
	case Substituted:
		return "substituted"
	}
	return "bad" // a value this build does not know is never "good"
}

// Good reports whether this quality means the value can be used as-is —
// the single predicate almost every caller wants, so nobody re-derives
// `q == io.Good` and gets it subtly wrong when a fifth value appears.
func (q Quality) IsGood() bool { return q == Good }

// ParseQuality maps a String() token back to a Quality; ok is false for
// anything else. For a driver that carries quality over the wire as text
// (a REST-fronted rack, a store-and-forward relay) and for tests.
func ParseQuality(s string) (Quality, bool) {
	switch s {
	case "good":
		return Good, true
	case "stale":
		return Stale, true
	case "bad":
		return Bad, true
	case "notConnected":
		return NotConnected, true
	case "substituted":
		return Substituted, true
	}
	return Bad, false
}

// QualityReporter is an optional refinement a Driver may also implement:
// say, per tag, how much its last delivered value is worth believing.
//
// The runtime calls Quality after each successful input read and publishes
// what it returns; the server puts the non-Good entries on every frame. A
// driver that does not implement this reports nothing, and every tag it
// delivers is Good — which is exactly the behaviour that existed before,
// so implementing it is never required.
//
// Only NON-GOOD entries need to appear in the returned map: a name that is
// absent is Good. That is not just a convenience, it is the payload budget
// — a healthy 10,000-tag controller sends an empty map, and a controller
// with one dead RTU sends the forty tags behind it. A driver that returns
// Good entries is not wrong, merely wasteful; the runtime drops them.
//
// The map is READ, not retained: the runtime copies what it needs before
// returning, so a driver may hand back the same map every call.
//
// The natural implementation is the one the Sparkplug host driver has for
// free: a node that has never birthed → NotConnected on its metrics; a node
// that birthed and then died (or whose __Online went false) → Stale on the
// values it left behind; an individual metric the edge marked with a bad
// datatype/quality → Bad.
type QualityReporter interface {
	Driver
	Quality() map[string]Quality
}

// RefusalReporter is an optional refinement for a driver whose source can
// refuse to serve PART of a tag for good — a Logix controller refusing an
// AOI or UDT member whose External Access is None. The driver assembles
// such a member as its type's zero so the tag keeps its shape; this says
// which members those are, so nothing takes that zero for a reading.
//
// It is narrower than a Bad quality on a member path, on purpose: a comms
// fault, a held value or an instance member reported Bad is a reading gone
// wrong, and an alarm must keep annunciating on it; a refused member never
// was a reading. Only a driver that KNOWS a member is refused says so.
//
// RefusedMembers lists the refused members as member paths under the
// tag's name ("Pump.Span", "Arr[2].X"), sorted; nil when there are none.
// RefusedRevision moves whenever that list changes, and is cheap (no
// allocation), so a caller asking per scan re-reads the list only then.
// It is 0 until the first refusal, and only then: a caller may take 0 to
// mean "nothing refused" without reading the list. It never moves back.
// A driver moves the revision BEFORE it publishes the zero, so a reader
// that sees the zero sees the refusal too. Both are called from goroutines
// other than the one reading inputs and must be safe for that.
type RefusalReporter interface {
	Driver
	RefusedRevision() uint64
	RefusedMembers() []string
}

// SetRefused sets the members the Memory driver's "source" refuses to
// serve (io.RefusalReporter), so a test or a simulation can exercise the
// refused-member path without a Logix controller. The values themselves
// are whatever the test sets; a real driver would serve zeros.
func (m *Memory) SetRefused(members ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refused = append([]string(nil), members...)
	sort.Strings(m.refused)
	m.rev++
}

// RefusedRevision is Memory's io.RefusalReporter revision: it moves on
// every SetRefused.
func (m *Memory) RefusedRevision() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rev
}

// RefusedMembers is what SetRefused last set, sorted.
func (m *Memory) RefusedMembers() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.refused) == 0 {
		return nil
	}
	return append([]string(nil), m.refused...)
}

// SetQuality marks one tag's quality on the Memory driver, so a test — or a
// simulation standing in for a plant that can lose an RTU — can exercise
// the whole quality path end to end without a field bus. Setting Good
// clears the entry, which keeps Memory's report the same "non-Good only"
// shape a real driver's is.
func (m *Memory) SetQuality(name string, q Quality) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if q == Good {
		delete(m.q, name)
		return
	}
	if m.q == nil {
		m.q = map[string]Quality{}
	}
	m.q[name] = q
}

// Quality is Memory's QualityReporter implementation: whatever SetQuality
// has been told, as a copy (the caller may hold it past the next write).
func (m *Memory) Quality() map[string]Quality {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.q) == 0 {
		return nil
	}
	out := make(map[string]Quality, len(m.q))
	for k, v := range m.q {
		out[k] = v
	}
	return out
}

// Memory satisfies both optional driver refinements — the point being that
// the driver every test and every loopback wiring already uses exercises
// the same paths a real field bus does.
var (
	_ BatchReader     = (*Memory)(nil)
	_ QualityReporter = (*Memory)(nil)
	_ RefusalReporter = (*Memory)(nil)
)
