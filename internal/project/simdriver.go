package project

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/wirebind"
)

// The simulated driver and the offline channel: what stands in for a field
// driver and a peer in the browser playground (project_js.go), where every
// driver is one, and in sim-only (simmode.go), where a kind that reaches a
// device is replaced by one.

// simulated stands in for a field driver: a loopback that is always
// online. The first one in a project claims its declared inputs, so they
// read their init: until something writes them (a comms input, the way a
// real driver's input reads before first delivery) and every __Online
// companion reads TRUE: the simulated device is answering.
type simulated struct {
	*nio.Memory
	typ    string
	inputs []string
	// running are companions besides __Online that read TRUE: a siemens
	// driver's <name>__Run (the simulated CPU is in RUN).
	running []string
	// reports are the written tags with a __Reported or __ReportedGood
	// companion (a sparkplug-host driver's): the simulated site has every
	// value from the moment it is written, and reports it.
	reports map[string]simReport
}

// simReport is the declared companions of one written tag; "" for one that
// is not declared.
type simReport struct{ value, good string }

// WriteOutputs also reports what is written, as a site that answers does:
// until the first write __Reported is NotConnected and __ReportedGood FALSE.
func (s *simulated) WriteOutputs(v nio.Values) error {
	if len(s.reports) == 0 {
		return s.Memory.WriteOutputs(v)
	}
	out := maps.Clone(v)
	for name, r := range s.reports {
		val, written := v[name]
		if !written {
			continue
		}
		if r.value != "" {
			out[r.value] = val
			s.SetQuality(r.value, nio.Good)
		}
		if r.good != "" {
			out[r.good] = true
		}
	}
	return s.Memory.WriteOutputs(out)
}

// reportWritten finds the companions among the inputs s has claimed.
func (s *simulated) reportWritten(defs []runtime.TagDef) {
	claimed := map[string]bool{}
	for _, name := range s.inputs {
		claimed[name] = true
	}
	s.reports = map[string]simReport{}
	none := nio.Values{}
	for _, def := range defs {
		if def.Role != runtime.RoleOutput {
			continue
		}
		var r simReport
		if name := def.Name + "__Reported"; claimed[name] {
			r.value = name
			s.SetQuality(name, nio.NotConnected)
		}
		if name := def.Name + "__ReportedGood"; claimed[name] {
			r.good = name
			none[name] = false
		}
		if r != (simReport{}) {
			s.reports[def.Name] = r
		}
	}
	_ = s.Memory.WriteOutputs(none)
}

func newSimulated(d DriverConfig) *simulated {
	s := &simulated{Memory: nio.NewMemory(), typ: strings.ToLower(d.Type)}
	if s.typ == "siemens" {
		s.running = []string{siemensRunTagFor(d.Name)}
	}
	return s
}

func (s *simulated) InputNames() []string { return s.inputs }

// simulatedBeside is the simulated driver of a set that has others too (the
// runtime's status, a replay): io.Multi routes by name, so it also says
// which outputs it takes: every one the others do not.
type simulatedBeside struct {
	*simulated
	outputs []string
}

func (s *simulatedBeside) OutputNames() []string { return s.outputs }
func (s *simulatedBeside) Unwrap() nio.Driver    { return s.simulated }

// offlineChannel stands in for a channel with no peer: every request fails
// as unreachable (STATUS -2), the way a channel whose peer is down does.
type offlineChannel struct{}

var errOffline = errors.New("channels do not reach a peer here: there is no network")

func (offlineChannel) Read(context.Context, string, ir.Value, string) (ir.Value, error) {
	return ir.Value{}, errOffline
}
func (offlineChannel) Write(context.Context, string, ir.Value, string) error { return errOffline }
func (offlineChannel) Close() error                                          { return nil }

// oneSimulated: a simulated driver declares no outputs, so an io.Multi of
// them cannot route (it runs alone). When a set has simulated drivers, one
// stands in for them all: the first, which claims every declared input and
// reads every __Online TRUE (simulateDrivers), as a lone driver does. Beside
// others it takes what they do not. It is false for a set with none.
func oneSimulated(named []nio.NamedDriver, tags []TagConfig, wired *wirebind.Set) (nio.Driver, bool, error) {
	var sim *simulated
	var name string
	var others []nio.NamedDriver
	for _, n := range named {
		s, ok := n.Driver.(*simulated)
		switch {
		case !ok:
			others = append(others, n)
		case sim == nil:
			sim, name = s, n.Name
		}
	}
	if sim == nil {
		return nil, false, nil
	}
	if len(others) == 0 {
		return sim, true, nil
	}
	defs, err := tagDefs(tags)
	if err != nil {
		return nil, true, err
	}
	in, out := ownedBy(others)
	beside := &simulatedBeside{simulated: sim}
	for _, d := range defs {
		switch {
		case d.Role == runtime.RoleInput && !in[d.Name]:
			sim.inputs = append(sim.inputs, d.Name)
		case d.Role == runtime.RoleOutput && !out[d.Name]:
			beside.outputs = append(beside.outputs, d.Name)
		}
	}
	simMembers(beside, wired)
	m, err := nio.NewMulti(append([]nio.NamedDriver{{Name: name, Driver: beside}}, others...)...)
	if err != nil {
		return nil, true, err
	}
	return m, true, nil
}

// ownedBy is the inputs and outputs drivers say are theirs.
func ownedBy(drivers []nio.NamedDriver) (in, out map[string]bool) {
	in, out = map[string]bool{}, map[string]bool{}
	for _, n := range drivers {
		if o, ok := n.Driver.(interface{ InputNames() []string }); ok {
			for _, t := range o.InputNames() {
				in[t] = true
			}
		}
		if o, ok := n.Driver.(interface{ OutputNames() []string }); ok {
			for _, t := range o.OutputNames() {
				out[t] = true
			}
		}
	}
	return in, out
}

// simulateDrivers gives the simulated driver of a project, if it has one, the
// inputs it claims and makes its devices read as online.
func simulateDrivers(defs []runtime.TagDef, named []nio.NamedDriver, d nio.Driver) {
	var first *simulated
	host := false // only a sparkplug-host driver has __Reported companions
	running := map[string]bool{}
	for _, n := range named {
		if s, ok := n.Driver.(*simulated); ok {
			if first == nil {
				first = s
			}
			host = host || s.typ == "sparkplug-host"
			for _, r := range s.running {
				running[r] = true
			}
		}
	}
	if first == nil {
		return
	}
	_, beside := d.(*nio.Multi) // then oneSimulated gave it its inputs
	online := nio.Values{}
	for _, def := range defs {
		if def.Role != runtime.RoleInput {
			continue
		}
		if !beside {
			first.inputs = append(first.inputs, def.Name)
		} else if !slices.Contains(first.inputs, def.Name) {
			continue // another driver's
		}
		if strings.HasSuffix(def.Name, "__Online") || running[def.Name] {
			online[def.Name] = true
		}
	}
	_ = first.WriteOutputs(online)
	if host {
		first.reportWritten(defs)
	}
}
