//go:build !js

package devbind

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/wiring"
)

// The members mode's IO-Link port wiring and types, on a controller only:
// the playground runs port devices in tags mode (portwiring_js.go refuses
// them in members mode), so this stays out of its wasm (#1458 slice 16).

// portsMembersRefusal is nil on a controller: members mode carries ports.
func portsMembersRefusal(*device) error { return nil }

// usePortMembers moves a master's ports to members mode's names.
func usePortMembers(d *device) {
	for _, p := range d.ports {
		p.useMembers()
	}
}

// portWiring appends the master's ports' wirings (one per IODD type) and
// instances to f, after the master's own.
func (d *device) portWiring(f *wiring.File, byKey map[string]string, taken map[string]bool) {
	for _, p := range d.ports {
		key := "port\x00" + p.dev.TypeName
		name, ok := byKey[key]
		if !ok {
			base := portWiringName(p.dev.TypeName)
			name = base
			for n := 2; taken[strings.ToLower(name)]; n++ {
				name = fmt.Sprintf("%s_%d", base, n)
			}
			byKey[key], taken[strings.ToLower(name)] = name, true
			f.Wirings = append(f.Wirings, p.wiring(name))
		}
		f.Instances = append(f.Instances, p.instance(name))
	}
}

// portMemberRefusal is what members mode refuses of a port: a name the
// members mode's own members take.
func (p *portDev) portMemberRefusal() error {
	for _, m := range p.dev.Members {
		for _, own := range []string{PortIdentity, PortIdentityFault, CmdGroup} {
			if strings.EqualFold(m.Name, own) {
				return fmt.Errorf("port device %s (%s port %d): its IODD's item %s has the name of a member members mode adds (%s, %s, %s): keep device-commands: tags", p.Name, p.Master, p.Num, m.Name, PortIdentity, PortIdentityFault, CmdGroup)
			}
		}
	}
	for _, c := range p.dev.Commands {
		if strings.EqualFold(c.Name, PortRearm) {
			return fmt.Errorf("port device %s (%s port %d): its IODD's process data out item %s has the name of the member that re-arms the port (Cmd.%s): keep device-commands: tags", p.Name, p.Master, p.Num, c.Name, PortRearm)
		}
	}
	return nil
}

// wiring is the wiring of the port's IODD type: every port of that type,
// on any master, uses it, so the master and the port are params.
func (p *portDev) wiring(name string) wiring.Wiring {
	w := wiring.Wiring{
		Pos:    wiring.Pos{File: fmt.Sprintf("devices: %s port %d", p.Master, p.Num)},
		Name:   name,
		Type:   p.dev.TypeName,
		Params: map[string]wiring.Param{"master": {}, "port": {}},
		Sources: map[string]wiring.Source{portSource: {
			Driver: wiring.IOLinkPort,
			Keys:   map[string]any{"master": "{master}", "port": "{port}"},
		}},
		Members: map[string]wiring.Member{},
	}
	from := func(item, unit, desc string) {
		w.Members[item] = wiring.Member{Kind: wiring.From, Source: portSource, Addr: map[string]any{"item": item}, Unit: unit, Desc: desc}
	}
	for _, m := range p.dev.Members {
		from(m.Name, m.Unit, m.Desc)
	}
	from(PortIdentity, "", "identity check (0 Ok, 1 NoDevice, 2 WrongDevice, 3 Unchecked, 4 AwaitingRearm)")
	from(PortIdentityFault, "", "wrong, missing or unconfirmed device on the port (true until the port is re-armed)")
	if p.dev.Out != nil {
		for _, c := range p.dev.Commands {
			w.Members[CmdGroup+"."+c.Name] = wiring.Member{
				Kind: wiring.To, Source: portSource, Addr: map[string]any{"item": c.Name}, Unit: c.Unit, Desc: c.Desc,
			}
		}
		w.Members[CmdGroup+"."+PortRearm] = wiring.Member{
			Kind: wiring.To, Source: portSource, Addr: map[string]any{"item": PortRearm}, Event: true,
			Desc: "pulse to let the port send its process data out, after the controller starts or the device on the port is swapped",
		}
	}
	w.Alarms = []wiring.AlarmRule{{
		Member:   PortIdentityFault,
		Name:     "{name}: wrong, missing or unconfirmed device on {master} port {port}",
		Priority: "high",
		Class:    "iolink",
		Notes:    "The IO-Link identity check: the device on the port is not the one its IODD describes, or the port has not been re-armed since the controller started or the device went wrong (docs/design/iolink.md §6.2). Its process data out is held back; pulse the port's Cmd.Rearm once the device is confirmed.",
	}}
	return w
}

// instance is the port as an instance of its type's wiring.
func (p *portDev) instance(wiringName string) wiring.Instance {
	return wiring.Instance{
		Name: p.Name, Type: p.dev.TypeName, Wiring: wiringName,
		Desc:   fmt.Sprintf("%s port %d: %s", p.Master, p.Num, p.dev.IODD.Identity.DeviceName),
		Params: map[string]any{"master": p.Master, "port": p.Num},
		Pos:    wiring.Pos{File: fmt.Sprintf("devices: %s port %d", p.Master, p.Num)},
	}
}

// portTypesST renders the port types members mode declares: the IODD's
// items, Identity and IdentityFault, and Cmd (the process data out items and
// Rearm) for a port with process data out. "" with no ports.
func (s *Set) portTypesST() string {
	byName := map[string]*portDev{}
	var names []string
	for _, d := range s.devices {
		for _, p := range d.ports {
			if _, ok := byName[p.dev.TypeName]; ok {
				continue
			}
			byName[p.dev.TypeName] = p
			names = append(names, p.dev.TypeName)
		}
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("(* The struct types of this project's IO-Link port devices (devices: ports:),\n" +
		"   from the IODDs it vendored in iodd/. Derived when the project loads. *)\n")
	b.WriteString("TYPE\n")
	line := func(name, typ, desc string) {
		fmt.Fprintf(&b, "    %s : %s;", name, strings.ToUpper(typ))
		if d := commentST(desc); d != "" {
			fmt.Fprintf(&b, " (* %s *)", d)
		}
		b.WriteString("\n")
	}
	for _, n := range names {
		p := byName[n]
		if p.dev.Out != nil {
			fmt.Fprintf(&b, "  %s_Cmd : STRUCT\n", n)
			for _, c := range p.dev.Commands {
				line(c.Name, c.Type, c.Desc)
			}
			line(PortRearm, "BOOL", "pulse to let the port send its process data out")
			b.WriteString("  END_STRUCT;\n")
		}
		fmt.Fprintf(&b, "  %s : STRUCT\n", n)
		for _, m := range p.dev.Members {
			line(m.Name, m.Type, m.Desc)
		}
		line(PortIdentity, "INT", "0 Ok, 1 NoDevice, 2 WrongDevice, 3 Unchecked, 4 AwaitingRearm")
		line(PortIdentityFault, "BOOL", "wrong, missing or unconfirmed device")
		if p.dev.Out != nil {
			fmt.Fprintf(&b, "    %s : %s_Cmd;\n", CmdGroup, n)
		}
		b.WriteString("  END_STRUCT;\n")
	}
	b.WriteString("END_TYPE\n")
	return b.String()
}

// commentST makes text safe inside an ST comment.
func commentST(s string) string {
	s = strings.ReplaceAll(s, "*)", "* )")
	s = strings.ReplaceAll(s, "(*", "( *")
	return strings.Join(strings.Fields(s), " ")
}

// PortOutPath is a path a port's process data out (or its valid flag) would
// have had as its master's command: <Master>.Cmd.<point>.
type PortOutPath struct {
	Path, Master string
	Port         int
}

// PortOutPaths are, as members mode spells them, every such path of every IO-Link
// master, its ports listed or free: none is a member (the master's Cmd never
// carries them, ruling A of slice 16), so naut check names the fix where a
// project writes one (and naut devices migrate, before a project moves).
func (s *Set) PortOutPaths() []PortOutPath {
	if s == nil {
		return nil
	}
	var out []PortOutPath
	for _, d := range s.devices {
		for _, pt := range d.prof.Points {
			if !pt.Writable {
				continue
			}
			if n, ok := d.portOf(pt.Name); ok {
				out = append(out, PortOutPath{Path: portOutKey(d.Name, pt.Name), Master: d.Name, Port: n})
			}
		}
	}
	return out
}

// PortRename is a port's tags-mode name and the member that replaces it in
// members mode (naut devices migrate renames by it).
type PortRename struct {
	Old, New string
	// Event says the member is an event: command (Rearm).
	Event bool
}

// PortRenames are the names a set's IO-Link port devices make in tags mode,
// with their members-mode spelling: <Port>_<item> to <Port>.Cmd.<item>,
// <Port>__Rearm to <Port>.Cmd.Rearm, <Port>__Identity and __IdentityFault to
// <Port>.Identity and <Port>.IdentityFault. The port's struct tag and its
// fields keep their names. Empty once the set is in members mode.
func (s *Set) PortRenames() []PortRename {
	if s == nil || s.members {
		return nil
	}
	var out []PortRename
	for _, d := range s.devices {
		for _, p := range d.ports {
			out = append(out,
				PortRename{Old: IdentityTag(p.Name), New: p.Name + "." + PortIdentity},
				PortRename{Old: IdentityFaultTag(p.Name), New: p.Name + "." + PortIdentityFault})
			if p.dev.Out == nil {
				continue
			}
			for _, c := range p.dev.Commands {
				out = append(out, PortRename{Old: CommandPortTag(p.Name, c.Name), New: PortCommandKey(p.Name, c.Name)})
			}
			out = append(out, PortRename{Old: RearmTag(p.Name), New: PortCommandKey(p.Name, PortRearm), Event: true})
		}
	}
	return out
}
