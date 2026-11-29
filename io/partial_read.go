package io

import (
	"sort"
	"strings"
)

// OnlineSuffix ends the name of a driver's online companion, the BOOL input
// that is TRUE while its device or peer answers: modbus's
// "<source>__Online", the OPC UA client's and EtherNet/IP's "<name>__Online",
// the Sparkplug host's "<site>__Online".
const OnlineSuffix = "__Online"

// OnlineTagger is a driver that names its online companions exactly (a
// manifest may name one anything, as the Sparkplug host's online-tag:
// does). A composite reads it to know which of a failed child's inputs say
// whether the child answers (PartialReadError.Offline); a driver without it
// is taken at its word that a companion's name ends in OnlineSuffix.
type OnlineTagger interface {
	OnlineTags() []string
}

// OnlineTagsOf is d's online companions: its own list when it has one
// (OnlineTagger), else every input it declares whose name ends in
// OnlineSuffix (case folded).
func OnlineTagsOf(d Driver) []string {
	if ot, ok := d.(OnlineTagger); ok {
		return ot.OnlineTags()
	}
	owner, ok := d.(tagOwner)
	if !ok {
		return nil
	}
	var out []string
	for _, name := range owner.InputNames() {
		if len(name) > len(OnlineSuffix) && strings.EqualFold(name[len(name)-len(OnlineSuffix):], OnlineSuffix) {
			out = append(out, name)
		}
	}
	return out
}

// PartialReadError is the error of a read that some of a composite driver's
// children failed while the others delivered (Multi.ReadInputsInto, #1502).
// The delivery holds the healthy children's values only, so the runtime
// still takes it: one driver that cannot read no longer freezes every
// other driver's inputs. Held are the failed children's inputs, not
// delivered, which keep their last value and read Stale; Offline are the
// failed children's online companions, which the runtime writes FALSE for
// as long as the read fails, so their comms-loss alarms fire and the alarms
// on their values stand down. Error names each failed child.
//
// Experimental: the shape may change while struct wiring (#1458) settles.
type PartialReadError struct {
	err     error
	held    []string
	offline []string
}

// NewPartialReadError is a PartialReadError for err: held are the inputs
// not delivered, offline the online companions among them (each sorted
// and copied here).
func NewPartialReadError(err error, held, offline []string) *PartialReadError {
	e := &PartialReadError{err: err, held: append([]string(nil), held...), offline: append([]string(nil), offline...)}
	sort.Strings(e.held)
	sort.Strings(e.offline)
	return e
}

func (e *PartialReadError) Error() string {
	if e.err == nil {
		return "some children of a composite driver failed their read"
	}
	return e.err.Error()
}

func (e *PartialReadError) Unwrap() error { return e.err }

// Held is the inputs not delivered, sorted: the caller's own slice.
func (e *PartialReadError) Held() []string { return append([]string(nil), e.held...) }

// Offline is the failed children's online companions, sorted: the
// caller's own slice.
func (e *PartialReadError) Offline() []string { return append([]string(nil), e.offline...) }
