package devbind

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/devprofile"
)

// IO-Link port devices in members mode (#1458 slice 16, design §12): each
// port is an instance of a wiring of its IODD's type, beside its master's.
// The wiring only places what the master's port adapter (port.go) already
// makes: the decode of the process data, the identity check and the gate on
// process data out stay there. Its one source is an iolink-port source
// (wiring.IOLinkPort): no connection of its own, the master's session
// carries it, and its companion is the master's <Master>__Online.
//
// The instance's members:
//
//	<Port>.<item>          from: each process data in item, as the IODD types it
//	<Port>.Identity        from: the identity check (0 Ok … 4 AwaitingRearm)
//	<Port>.IdentityFault   from: the device on the port is not confirmed
//	<Port>.Cmd.<item>      to:   each process data out item, a level
//	<Port>.Cmd.Rearm       to:   event: the pulse that lets the port send
//
// In tags mode the same values are the port's struct tag, <Port>__Identity,
// <Port>__IdentityFault, <Port>_<item> and <Port>__Rearm.

// The members a port instance adds to its IODD's items.
const (
	PortIdentity      = "Identity"
	PortIdentityFault = "IdentityFault"
	PortRearm         = "Rearm"
)

// portSource is the name of a port wiring's one source.
const portSource = "port"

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

// portWiringName is the name of the wiring of a port type.
func portWiringName(typ string) string { return "iolink_" + typ }

// PortCommandKey is a port's process data out item (or Rearm, PortRearm)
// as members mode spells it: <Port>.Cmd.<item>.
func PortCommandKey(port, item string) string { return port + "." + CmdGroup + "." + item }

// portOutKey is the hidden name the master's own session binds a port's
// process data out point under in members mode: <Master>.Cmd.<point>, a
// path the master's TYPE does not have (a point a port drives has no Cmd
// member), so no tag, member or client can write it; only the port's gate
// puts a value there.
func portOutKey(master, point string) string { return master + "." + CmdGroup + "." + point }

// memberStructs are the device types as members mode declares them: a
// master's points that its ports drive (process data out and its valid
// flag, owned) are no command of its own, so they leave its Cmd. Rows of one
// type must agree on which those are, since they share the type.
func (s *Set) memberStructs() ([]devprofile.Struct, error) {
	owned := map[string]map[string]bool{} // type -> owned point -> true
	from := map[string]string{}           // type -> the row that decided it
	for _, d := range s.devices {
		typ := d.prof.TypeName()
		set := map[string]bool{}
		for _, pt := range d.points {
			if pt.Writable && d.owned(pt.Name) {
				set[pt.Name] = true
			}
		}
		if prev, ok := owned[typ]; ok {
			if !sameSet(prev, set) {
				return nil, fmt.Errorf("devices %s and %s are both of type %s, and their ports: drive different process data out points (%s and %s): in members mode a type's Cmd is one for every row; give the rows the same ports with process data out, or keep device-commands: tags",
					from[typ], d.Name, typ, setList(prev), setList(set))
			}
			continue
		}
		owned[typ], from[typ] = set, d.Name
	}
	out := make([]devprofile.Struct, 0, len(s.types))
	for _, st := range s.types {
		o := owned[st.Name]
		if len(o) == 0 {
			out = append(out, st)
			continue
		}
		cp := st
		cp.Points = append([]devprofile.Point(nil), st.Points...)
		for i := range cp.Points {
			if o[cp.Points[i].Name] {
				cp.Points[i].Writable = false
			}
		}
		out = append(out, cp)
	}
	return out, nil
}

func sameSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func setList(m map[string]bool) string {
	if len(m) == 0 {
		return "none"
	}
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}
