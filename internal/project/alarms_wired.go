package project

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/wirebind"
	"github.com/joyautomation/nautilus/wiring"
)

// The instances' alarms (struct wiring slice 9b, #1458), worked out when the
// manifest loads so a bad priority or delay is a load error:
//
//   - each wiring alarm becomes a rule over its instance's member, read
//     after the manifest's own rules (a project rule on the member wins), and
//     enabled while the connection the member comes from answers, so a
//     device that drops off holds its alarms off instead of freezing them;
//   - each connection raises a comms-loss alarm while it does not answer:
//     <Instance>__Offline for an instance's only connection,
//     <Instance>_<source>__Offline for one of several, <driver>__Offline
//     once for a shared OPC UA session. It fails active, as a devices: row's.
//
// composeAlarmSet folds them in with the manifest's and the devices' alarms,
// the one composition naut run, naut test, naut check and the tuning overlay
// share.

// wiredAlarmSet is what the instances add to the alarms.
type wiredAlarmSet struct {
	rules []alarm.Rule
	comms []wiredComm
	// off are the ids the instances turned off (alarms: M: false and
	// offline-alarm: false): a tuning row naming one is a warning, not an
	// error. offWarns are naut check's lines for the comms ones.
	off      map[string]bool
	offWarns []string
	// subsets are the subset companions the alarms' enables name, by
	// instance (memberEnables): composeWiring declares them.
	subsets map[string][]runtime.OnlineSubset
	// enable is each wired member's enable (memberEnables), for the alarms
	// the asset types declare on them.
	enable map[string]string
}

// wiredComm is one connection's comms-loss alarm.
type wiredComm struct {
	id, online, name, equipment string
	priority                    alarm.Priority
	onDelay                     time.Duration
}

// wiredAlarmsOf works out the instances' alarms from the resolved set.
func wiredAlarmsOf(set *wirebind.Set, m *Manifest, types map[string]*ir.Type) (*wiredAlarmSet, error) {
	if set == nil || len(set.Instances) == 0 {
		return nil, nil
	}
	out := &wiredAlarmSet{off: map[string]bool{}}
	var errs []string
	companion := func(c wirebind.Conn) string {
		if c.Shared {
			return m.sharedCompanion(c)
		}
		return c.Online()
	}
	enable, subsets, err := memberEnablesSubsets(set, types, m.devices.Rows(), companion)
	if err != nil {
		return nil, err
	}
	out.subsets, out.enable = subsets, enable

	// Shared sessions: one alarm per driver, however many instances and
	// wirings read it; the wirings' tunings must agree.
	type shared struct {
		driver string
		what   string // what the companion watches
		tuning *wiring.Tuning
		from   string // the wiring the tuning came from
	}
	sharedBy := map[string]*shared{}
	var sharedOrder []string

	for _, in := range set.Instances {
		for _, a := range in.Alarms {
			rule := alarm.Rule{
				Match:  alarm.Match{Tag: in.Name, Member: a.Member},
				Name:   a.Name,
				Class:  a.Class,
				Notes:  a.Notes,
				Enable: enable[ir.NameKey(in.Name+"."+a.Member)],
			}
			if a.Priority != "" {
				pr, err := alarm.ParsePriority(a.Priority)
				if err != nil {
					errs = append(errs, fmt.Sprintf("%s: instance %s: alarm on %s: priority: %v", posText(a.Pos), in.Name, a.Member, err))
				}
				rule.Priority = &pr
			}
			if a.OnDelay != "" {
				d, err := tuneDelay(a.OnDelay)
				if err != nil {
					errs = append(errs, fmt.Sprintf("%s: instance %s: alarm on %s: on-delay: %v", posText(a.Pos), in.Name, a.Member, err))
				}
				ad := alarm.Duration(d)
				rule.OnDelay = &ad
			}
			out.rules = append(out.rules, rule)
		}
		for _, p := range in.AlarmsOff {
			out.off[in.Name+"."+p] = true
		}
		for _, c := range in.Conns {
			if _, port := c.PortMaster(); port {
				continue // the master's own connection raises its comms-loss alarm
			}
			if c.Shared {
				on := companion(c)
				sh := sharedBy[on]
				if sh == nil {
					sh = &shared{driver: c.Driver, what: sharedWhat(c)}
					sharedBy[on] = sh
					sharedOrder = append(sharedOrder, on)
				}
				if c.Offline != nil {
					switch {
					case sh.tuning == nil:
						sh.tuning, sh.from = c.Offline, in.Wiring
					case *sh.tuning != *c.Offline:
						errs = append(errs, fmt.Sprintf("driver %s: wirings %s and %s tune its shared session's offline-alarm differently; it raises one alarm for every instance on it, so give it one tuning (or leave it out of all but one wiring)", c.Driver, sh.from, in.Wiring))
					}
				}
				continue
			}
			who := in.Name
			if len(in.Conns) > 1 {
				who = in.Name + " (source " + c.Source + ")"
			}
			wc := wiredComm{
				id: c.ID + "__Offline", online: c.Online(), equipment: in.Name,
				name: who + ": not answering (its alarms are suppressed until it answers)",
			}
			if len(in.Conns) > 1 {
				// An expression over several of the instance's connections is
				// held by their AND, so this one's loss holds it too.
				wc.name = who + ": not answering (its alarms, and those over several of " + in.Name + "'s connections, are suppressed until it answers)"
			}
			if c.Offline != nil && c.Offline.Off {
				out.off[wc.id] = true
				out.offWarns = append(out.offWarns, fmt.Sprintf("instance %s: offline-alarm is off for %s: when it stops answering nothing is raised, and the alarms on what it reads are suppressed meanwhile", in.Name, who))
				continue
			}
			if err := wc.tune(c.Offline); err != nil {
				errs = append(errs, fmt.Sprintf("instance %s: offline-alarm: %v", in.Name, err))
			}
			out.comms = append(out.comms, wc)
		}
	}
	for _, on := range sharedOrder {
		sh := sharedBy[on]
		wc := wiredComm{
			id: strings.TrimSuffix(on, "__Online") + "__Offline", online: on, equipment: sh.driver,
			name: sh.driver + ": " + sh.what + " is not answering (the alarms of the instances on it are suppressed until it answers)",
		}
		if sh.tuning != nil && sh.tuning.Off {
			out.off[wc.id] = true
			out.offWarns = append(out.offWarns, fmt.Sprintf("driver %s: offline-alarm is off (wiring %s): when the server stops answering nothing is raised, and the alarms of every instance on it are suppressed meanwhile", sh.driver, sh.from))
			continue
		}
		if err := wc.tune(sh.tuning); err != nil {
			errs = append(errs, fmt.Sprintf("wiring %s: driver %s: offline-alarm: %v", sh.from, sh.driver, err))
		}
		out.comms = append(out.comms, wc)
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return out, nil
}

func posText(p wiring.Pos) string {
	if p.Line > 0 {
		return fmt.Sprintf("%s:%d", p.File, p.Line)
	}
	return p.File
}

// tune applies an offline-alarm: tuning; the defaults are a devices: row's.
func (wc *wiredComm) tune(t *wiring.Tuning) error {
	wc.priority, wc.onDelay = alarm.High, 5*time.Second
	if t == nil {
		return nil
	}
	if t.Priority != "" {
		pr, err := alarm.ParsePriority(t.Priority)
		if err != nil {
			return fmt.Errorf("priority: %w", err)
		}
		wc.priority = pr
	}
	if t.OnDelay != "" {
		d, err := tuneDelay(t.OnDelay)
		if err != nil {
			return fmt.Errorf("on-delay: %w", err)
		}
		wc.onDelay = d
	}
	return nil
}

func tuneDelay(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	switch {
	case err != nil:
		return 0, fmt.Errorf("%q is not a duration (5s, 1m)", s)
	case d < 0:
		return 0, fmt.Errorf("%q is negative", s)
	}
	return d, nil
}

// system turns the comms-loss alarms into system alarms over rt.
func (w *wiredAlarmSet) system(rt *runtime.Runtime) []SystemAlarm {
	if w == nil {
		return nil
	}
	out := make([]SystemAlarm, 0, len(w.comms))
	for _, c := range w.comms {
		out = append(out, commsAlarm(rt, c.id, "__wired-offline."+c.id, c.online, c.name, c.equipment, c.priority, c.onDelay,
			"The connection's driver reports it unreachable ("+c.online+" is false). The alarms on what it reads are held off meanwhile, so what they would say is unknown until it answers again."))
	}
	return out
}

// memberEnables is each alarmed member's enable: the companion of the
// connection it comes from (a from: member), or of every connection an
// expr: reads through the expressions it reads, a devices: row's included
// (one: its companion; several of one instance's: that instance's
// <Instance>__Online, the AND of all its connections; none: no enable). A
// memory: member has none. Keys are NameKey("<Instance>.<Member>").
//
// An alarmed expression over some, but not all, of its own instance's
// connections (two of three) is held off by those alone (#1458 slice 9d):
// its enable is a subset companion, <Instance>_<srcA>_<srcB>__Online (its
// sources sorted), which the runtime computes as it does <Instance>__Online
// (runtime.InstanceDef.Subsets), so a down connection it does not read
// leaves it standing. The subsets this needs come back by instance.
func memberEnables(set *wirebind.Set, types map[string]*ir.Type, devices []devbind.Device, companion func(wirebind.Conn) string) (map[string]string, error) {
	out, _, err := memberEnablesSubsets(set, types, devices, companion)
	return out, err
}

func memberEnablesSubsets(set *wirebind.Set, types map[string]*ir.Type, devices []devbind.Device, companion func(wirebind.Conn) string) (map[string]string, map[string][]runtime.OnlineSubset, error) {
	type wired struct{ path, online string }
	var froms []wired
	// A devices: row is a connection an expression may read: its points are
	// <Device>.<point>, held while <Device>__Online is false.
	for _, d := range devices {
		froms = append(froms, wired{ir.NameKey(d.Name), d.Name + "__Online"})
	}
	own := map[string]map[string]bool{}        // instance -> its companions
	sourceOf := map[string]map[string]string{} // instance -> companion -> its source
	var multi []*wirebind.Instance             // instances with a combined companion
	type unit struct {
		in    *wirebind.Instance
		full  string
		reads []string
	}
	var units []unit
	for _, in := range set.Instances {
		conn := map[string]string{}
		own[in.Name] = map[string]bool{}
		sourceOf[in.Name] = map[string]string{}
		for _, c := range in.Conns {
			conn[c.Source] = companion(c)
			own[in.Name][companion(c)] = true
			sourceOf[in.Name][companion(c)] = c.Source
		}
		if len(in.Conns) > 1 {
			multi = append(multi, in)
		}
		siblings := map[string]bool{}
		if t, _, ok := ir.Lookup(types, in.Type); ok && t.Kind == ir.TypeStruct && t.Struct != nil {
			for _, f := range t.Struct.Fields {
				siblings[ir.NameKey(f.Name)] = true
			}
		}
		for _, mem := range in.Members {
			switch mem.Kind {
			case wiring.From, wiring.Both:
				froms = append(froms, wired{ir.NameKey(in.Key(mem)), conn[mem.Source]})
			case wiring.Expr:
				_, refs, err := st.RewriteExpr(in.Name, func(n string) bool { return siblings[ir.NameKey(n)] }, mem.Expr)
				if err != nil {
					continue // checkExprs reports it
				}
				u := unit{in: in, full: in.Name + "." + mem.Path}
				for _, r := range refs {
					if !r.Written {
						u.reads = append(u.reads, r.Full(in.Name))
					}
				}
				units = append(units, u)
			}
		}
	}
	covers := func(read, n string) bool {
		return read == n || strings.HasPrefix(n, read+".") || strings.HasPrefix(n, read+"[") || strings.HasPrefix(read, n+".") || strings.HasPrefix(read, n+"[")
	}
	targets := make([]string, len(units))
	reads := make([][]string, len(units))
	direct := make([]map[string]bool, len(units))
	for i, u := range units {
		targets[i], reads[i], direct[i] = u.full, u.reads, map[string]bool{}
		for _, r := range u.reads {
			k := ir.NameKey(r)
			for _, f := range froms {
				if covers(k, f.path) && f.online != "" {
					direct[i][f.online] = true
				}
			}
		}
	}
	edges := st.ExprEdges(targets, reads)

	out := map[string]string{}
	for _, f := range froms {
		out[f.path] = f.online
	}
	var subsets map[string][]runtime.OnlineSubset
	var errs []string
	for i, u := range units {
		got := map[string]bool{}
		seen := map[int]bool{}
		var walk func(int)
		walk = func(j int) {
			if seen[j] {
				return
			}
			seen[j] = true
			for o := range direct[j] {
				got[o] = true
			}
			for _, k := range edges[j] {
				walk(k)
			}
		}
		walk(i)
		var list []string
		for o := range got {
			list = append(list, o)
		}
		sort.Strings(list)
		// Several: the combined companion of an instance whose connections
		// cover them all (the expression's own, unless they are another's).
		within := func(in *wirebind.Instance) bool {
			for _, o := range list {
				if !own[in.Name][o] {
					return false
				}
			}
			return true
		}
		// An instance whose connections are exactly these first; else the
		// expression's own, if it covers them; else any that does. With
		// shared sessions two instances can cover one list, and a wider
		// other one would hold the alarm off for a connection that nothing
		// on this instance says is down.
		var cover *wirebind.Instance
		subset := ""
		if len(list) > 1 {
			for _, in := range multi {
				if cover == nil && within(in) && len(own[in.Name]) == len(list) {
					cover = in
				}
			}
			// Some of its own instance's connections, alarmed: a subset
			// companion over exactly those.
			if cover == nil && within(u.in) && len(own[u.in.Name]) > len(list) && alarmed(u.in, strings.TrimPrefix(u.full, u.in.Name+".")) {
				srcs := make([]string, 0, len(list))
				for _, o := range list {
					srcs = append(srcs, sourceOf[u.in.Name][o])
				}
				sort.Strings(srcs)
				subset = u.in.Name + "_" + strings.Join(srcs, "_") + "__Online"
				if subsets == nil {
					subsets = map[string][]runtime.OnlineSubset{}
				}
				if !slices.ContainsFunc(subsets[u.in.Name], func(s runtime.OnlineSubset) bool { return s.Name == subset }) {
					subsets[u.in.Name] = append(subsets[u.in.Name], runtime.OnlineSubset{Name: subset, Of: list})
				}
			}
			if cover == nil && subset == "" && len(u.in.Conns) > 1 && within(u.in) {
				cover = u.in
			}
			for _, in := range multi {
				if cover == nil && within(in) {
					cover = in
				}
			}
		}
		switch {
		case len(list) == 1:
			out[ir.NameKey(u.full)] = list[0]
		case subset != "":
			out[ir.NameKey(u.full)] = subset
		case cover != nil:
			out[ir.NameKey(u.full)] = cover.Name + "__Online"
		case len(list) > 1:
			if !alarmed(u.in, strings.TrimPrefix(u.full, u.in.Name+".")) {
				continue // no alarm needs one tag that covers them all
			}
			errs = append(errs, fmt.Sprintf("instance %s: the alarm on %s: its expression reads the connections of more than one instance or device (%s), and no one tag says they all answer, so the alarm could not be held off while one is down; alarm a member of one instance's connections, or compute it in a program", u.in.Name, u.full, strings.Join(list, ", ")))
		}
	}
	if len(errs) > 0 {
		return nil, nil, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return out, subsets, nil
}

func alarmed(in *wirebind.Instance, member string) bool {
	for _, a := range in.Alarms {
		if strings.EqualFold(a.Member, member) {
			return true
		}
	}
	return false
}

// commsAlarm is a comms-loss system alarm over a companion: in alarm while
// it is not known to be TRUE, so a companion never delivered (a device not
// heard from since boot) raises it as one that went false does. The other
// half of the suppression the device's alarms' enable: does.
func commsAlarm(rt *runtime.Runtime, id, tag, online, name, equipment string, pr alarm.Priority, onDelay time.Duration, notes string) SystemAlarm {
	return SystemAlarm{
		Def: alarm.Def{
			ID: id, Tag: tag, Name: name,
			Priority: pr, Class: "comms", Equipment: equipment,
			OnDelay:     onDelay,
			AckRequired: true, AutoClear: true, Shelvable: true,
			Notes: notes,
		},
		Active: func() bool {
			v, ok := rt.Tags().ReadPath(online)
			b, isBool := v.(bool)
			return !(ok && isBool && b)
		},
	}
}

// InputReadAlarmID is the system alarm raised while the runtime's input read
// fails: the failing driver's values are held at their last reading, and so
// are the alarms on them (every value, when the project has one driver).
const InputReadAlarmID = "nautilus.input-read"

// inputReadAlarm watches the runtime's input read (runtime.InputReadFailing).
// It names the project's drivers; which one fails is the error, the scan
// stats' lastIOError and the log's. Since #1502 the others keep delivering.
func (p *Project) inputReadAlarm(rt *runtime.Runtime) SystemAlarm {
	names := make([]string, 0, len(p.drivers))
	for _, d := range p.drivers {
		if d.Name != "" {
			names = append(names, d.Name)
		}
	}
	who := "the driver"
	if len(names) > 0 {
		who = "drivers " + strings.Join(names, ", ")
	}
	return SystemAlarm{
		Def: alarm.Def{
			ID: InputReadAlarmID, Tag: "__nautilus.input-read-failing",
			Name:     "Input read failing (" + who + "): the failing driver's values, and the alarms on them, are held at their last reading",
			Priority: alarm.High, Class: "comms",
			OnDelay:     5 * time.Second,
			AckRequired: true, AutoClear: true, Shelvable: true,
			Notes: "The runtime's read of its inputs returned an error. The driver that failed (named in the error) has its values held at their last reading, read Stale, and its __Online companions read FALSE, so its comms-loss alarm fires; every other driver's values keep arriving. A project with one driver holds them all. The error is the scan stats' lastIOError (/api/state) and the log's.",
		},
		Active: rt.InputReadFailing,
	}
}

// alarmSet is the composed alarms: the definitions (the manifest's, its
// alarm files', the devices' and the instances') and the system alarms
// beside them (comms loss per device and connection, the input read), both
// untuned, and the ids the project turned off.
type alarmSet struct {
	defs []alarm.Def
	sys  []SystemAlarm
	off  map[string]bool
}

// composeAlarmSet is the one composition: naut run and naut test build the
// engine from it, naut check checks it, and the tuning overlay is applied
// over it. An id two of them share is refused, whichever two.
func (p *Project) composeAlarmSet(rt *runtime.Runtime) (alarmSet, error) {
	after := p.deviceAlarmRules()
	if w := p.wiredAlarms; w != nil && len(w.rules) > 0 {
		after = append(after, alarm.File{Path: "wiring:", Rules: w.rules})
	}
	after = append(after, p.plantAlarmRules()...)
	defs, err := p.Alarms.alarmConfig().ComposeAfter(p.deviceAlarmFiles(), after, p.alarmTagInfo(rt))
	if err != nil {
		return alarmSet{}, err
	}
	sys := append(p.deviceCommsAlarms(rt), p.wiredAlarms.system(rt)...)
	if p.Runtime.Driver != nil {
		sys = append(sys, p.inputReadAlarm(rt))
	}
	from := make(map[string]string, len(defs)+len(sys))
	for _, d := range defs {
		from[d.ID] = "the alarm " + d.ID + " (" + d.Source + ")"
	}
	for _, s := range sys {
		if prev, dup := from[s.Def.ID]; dup {
			return alarmSet{}, fmt.Errorf("alarm %q is both %s and the system alarm %q: an id is declared once (rename the instance, device or driver)", s.Def.ID, prev, s.Def.Name)
		}
		from[s.Def.ID] = "the system alarm " + s.Def.Name
	}
	var off map[string]bool
	if p.wiredAlarms != nil {
		off = p.wiredAlarms.off
	}
	return alarmSet{defs: defs, sys: sys, off: off}, nil
}
