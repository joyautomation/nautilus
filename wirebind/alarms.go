package wirebind

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/wiring"
)

// Alarm is one wiring alarm on one instance (slice 9b): the wiring's
// alarms: entry with the instance's alarms: tuning applied and its params
// substituted. The manifest makes it a rule over the instance's member
// (internal/project), enabled while the member's connection answers.
type Alarm struct {
	// Member is the member's path as the TYPE spells it: a top-level BOOL.
	Member string
	// Name and Notes are rendered: params, {name} and {desc} substituted.
	// Name "" is the alarm engine's default ("<desc> <member>").
	Name, Notes string
	// Priority, OnDelay and Class are as written ("" = the defaults); the
	// manifest parses and checks them.
	Priority, OnDelay, Class string
	Pos                      wiring.Pos
}

// alarms resolves the wiring's alarms for one instance and its tuning.
func (r *resolver) alarms(in *wiring.Instance, w *wiring.Wiring, typ *ir.Type, vals map[string]any, out *Instance) {
	// {desc} in an alarm's text falls back to the instance's name, as the
	// alarm engine's own {desc} does, so a name never reads " overload".
	av := make(map[string]any, len(vals))
	for k, v := range vals {
		av[k] = v
	}
	if d, _ := av["desc"].(string); d == "" {
		av["desc"] = in.Name
	}
	render := func(s string) string {
		if t, ok := substitute(s, av).(string); ok {
			return t
		}
		return s
	}
	tuned := map[string]bool{}
	for _, a := range w.Alarms {
		pos := w.Pos
		path, mt, err := canonical(typ, a.Member)
		if err != nil {
			r.add(pos, "instance %s: alarm on member %q: %v", in.Name, a.Member, err)
			continue
		}
		var mem *Member
		for i := range out.Members {
			if out.Members[i].Path == path {
				mem = &out.Members[i]
			}
		}
		switch {
		case strings.ContainsAny(path, ".["):
			// The alarm engine claims a struct tag's top-level BOOL members
			// only; a nested one would make no alarm at all.
			r.add(pos, "wiring %q: alarm on member %q: an alarm watches a top-level BOOL member of the type, and %s is inside %s; add a top-level member that mirrors it (%s: { expr: \"%s\" }) and alarm that", w.WiringName(), a.Member, path, ir.PathSegments(path)[0], lastSegment(path), path)
			continue
		case mt.Kind != ir.TypeBool:
			r.add(pos, "wiring %q: alarm on member %q: the member is %s; an alarm condition is a BOOL that is TRUE while in alarm", w.WiringName(), a.Member, mt)
			continue
		case mem != nil && mem.Kind == wiring.To:
			r.add(pos, "wiring %q: alarm on member %q: it is a to: command the program writes, not a condition the device reports; alarm its readback, or a from: or expr: member", w.WiringName(), a.Member)
			continue
		}
		al := Alarm{Member: path, Name: render(a.Name), Notes: render(a.Notes), Priority: a.Priority, OnDelay: a.OnDelay, Class: a.Class, Pos: pos}
		off := false
		for _, k := range sortedKeys(in.Alarms) {
			t := in.Alarms[k]
			if !strings.EqualFold(k, a.Member) && !strings.EqualFold(k, path) {
				continue
			}
			if tuned[strings.ToLower(path)] {
				r.add(in.Pos, "instance %s: alarms: %s is tuned twice: a member has one tuning", in.Name, k)
			}
			tuned[strings.ToLower(path)] = true
			if t.Off {
				off = true
				continue
			}
			if t.Name != "" {
				al.Name = render(t.Name)
			}
			if t.Notes != "" {
				al.Notes = render(t.Notes)
			}
			if t.Priority != "" {
				al.Priority = t.Priority
			}
			if t.OnDelay != "" {
				al.OnDelay = t.OnDelay
			}
			if t.Class != "" {
				al.Class = t.Class
			}
			al.Pos = in.Pos
		}
		if off {
			out.AlarmsOff = append(out.AlarmsOff, path)
			continue
		}
		if strings.ContainsAny(al.Name, "{}") {
			// The alarm engine reads a name as a template and has no escape.
			r.add(al.Pos, "instance %s: alarm on member %q: its name renders to %q, which has a brace (from a param or desc:); an alarm name may not contain { or }", in.Name, a.Member, al.Name)
			continue
		}
		out.Alarms = append(out.Alarms, al)
	}
}

// offline applies an instance's offline-alarm: to the connections it owns.
func (r *resolver) offline(in *wiring.Instance, w *wiring.Wiring, out *Instance) {
	o := in.OfflineAlarm
	if o == nil {
		return
	}
	for _, s := range sortedKeys(o.BySource) {
		t := o.BySource[s]
		found := false
		for i := range out.Conns {
			c := &out.Conns[i]
			if c.Source != s {
				continue
			}
			found = true
			if c.Shared {
				r.add(in.Pos, "instance %s: offline-alarm: %s is a shared OPC UA session (driver %s), whose one comms-loss alarm every instance on it shares: tune it on the wiring's source (offline-alarm: on source %s)", in.Name, s, c.Driver, s)
				continue
			}
			c.Offline = &t
		}
		if !found {
			if _, ok := w.Sources[s]; ok {
				r.add(in.Pos, "instance %s: offline-alarm: %s: the instance reads nothing from source %s, so it has no such connection", in.Name, s, s)
			}
		}
	}
	if !o.Off && o.All == nil {
		return
	}
	t := wiring.Tuning{Off: o.Off}
	if o.All != nil {
		t = *o.All
	}
	owns := false
	for i := range out.Conns {
		if !out.Conns[i].Shared {
			t := t
			out.Conns[i].Offline = &t
			owns = true
		}
	}
	if !owns {
		r.add(in.Pos, "instance %s: offline-alarm: tunes the connections the instance owns, and it owns none: a shared OPC UA session's one comms-loss alarm is tuned on the wiring's source (offline-alarm: on the source)", in.Name)
	}
}

func lastSegment(path string) string {
	segs := ir.PathSegments(path)
	for i := len(segs) - 1; i >= 0; i-- {
		if !strings.HasPrefix(segs[i], "[") {
			return segs[i]
		}
	}
	return path
}
