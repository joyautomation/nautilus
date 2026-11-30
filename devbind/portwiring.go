package devbind

import (
	"github.com/joyautomation/nautilus/devprofile"
	"strings"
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

// portOutPoint reports whether point is one of a port's own points that a
// program could write: in members mode no port's writable point is a master
// command, listed in ports: or not (#1458 slice 16, rulings A and B of
// #1549: a port with a device drives its process data out through its gate
// alone, and one TYPE serves every row of a profile). The process data out
// and its valid flag, and any other writable point of a port, such as the
// ice3's Port{n}_PdoU32. It stays a read-only member.
func (d *device) portOutPoint(point string) bool {
	_, ok := d.portOf(point)
	return ok
}

// portOf is the port a point belongs to: its name starts with the iolink:
// block's per-port prefix for that port (portPrefix), and no digit follows
// the number (Port1_ is not Port10_).
func (d *device) portOf(point string) (int, bool) {
	spec := d.prof.IOLink
	if spec == nil {
		return 0, false
	}
	pre := portPrefix(spec)
	if pre == "" {
		return 0, false
	}
	for n := 1; n <= spec.Ports; n++ {
		p := devprofile.PortPoint(pre, n)
		if strings.HasPrefix(point, p) && (len(point) == len(p) || point[len(p)] < '0' || point[len(p)] > '9') {
			return n, true
		}
	}
	return 0, false
}

// portPrefix is what every point of port {n} starts with: the common prefix
// of the iolink: block's templates, cut just past {n} and the separators
// that follow it ("Port{n}_"); "" when the templates share none with {n}.
func portPrefix(spec *devprofile.IOLinkSpec) string {
	var tmpls []string
	for _, t := range []string{spec.PDOutValid, spec.PDValid, spec.VendorID, spec.DeviceID, spec.Status} {
		tmpls = append(tmpls, t)
	}
	if spec.PDIn != nil {
		tmpls = append(tmpls, spec.PDIn.Point)
	}
	if spec.PDOut != nil {
		tmpls = append(tmpls, spec.PDOut.Point)
	}
	common, seen := "", false
	for _, t := range tmpls {
		if !strings.Contains(t, "{n}") {
			continue
		}
		if !seen {
			common, seen = t, true
			continue
		}
		i := 0
		for i < len(common) && i < len(t) && common[i] == t[i] {
			i++
		}
		common = common[:i]
	}
	at := strings.Index(common, "{n}")
	if at < 0 {
		return ""
	}
	end := at + len("{n}")
	for end < len(common) {
		c := common[end]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			break
		}
		end++
	}
	return common[:end]
}

// memberStructs are the device types as members mode declares them: an
// IO-Link master's Cmd never carries a port's process data out or its valid
// flag (#1458 slice 16, ruling A): a port with a device drives them through
// its gate, and a free port's raw process data out is not written in members
// mode (naut check names the fix). The point stays a read-only member. It is
// the profile's rule, so every row of a type agrees.
func (s *Set) memberStructs() []devprofile.Struct {
	byType := map[string]*device{}
	for _, d := range s.devices {
		if _, ok := byType[d.prof.TypeName()]; !ok {
			byType[d.prof.TypeName()] = d
		}
	}
	out := make([]devprofile.Struct, 0, len(s.types))
	for _, st := range s.types {
		d := byType[st.Name]
		if d == nil || d.prof.IOLink == nil {
			out = append(out, st)
			continue
		}
		cp := st
		cp.Points = append([]devprofile.Point(nil), st.Points...)
		for i := range cp.Points {
			if d.portOutPoint(cp.Points[i].Name) {
				cp.Points[i].Writable = false
			}
		}
		out = append(out, cp)
	}
	return out
}
