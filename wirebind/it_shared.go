package wirebind

import "github.com/joyautomation/nautilus/wiring"

// ITTag is what an IT-hardware manifest says about one of its struct tags
// (Env.ITTag, read by the project on a controller; nil in the browser).
type ITTag struct {
	// Type is the hw type the tag is a value of ("SwitchPort").
	Type string
	// Source is the manifest source that polls it.
	Source string
}

func isITDriver(t string) bool { return t == "snmp" || t == "redfish" || t == "prometheus" }

// fenceWrite refuses write: on a to: member whose source is no IT-hardware
// driver: only a manifest write is named that way.
func (r *resolver) fenceWrite(w *wiring.Wiring, pos wiring.Pos, name, path, source string) {
	if src, ok := w.Sources[source]; ok {
		if typ, _ := r.driverType(src.Driver); !isITDriver(typ) {
			r.add(pos, "wiring %q: member %q: write: on a to: member names an IT-hardware manifest write (snmp, redfish); a %s command takes its address keys directly", name, path, typ)
		}
	}
}

// overrideWrite is fenceWrite for an instance's wire: override.
func (r *resolver) overrideWrite(in *wiring.Instance, w *wiring.Wiring, path, source string) {
	if src, ok := w.Sources[source]; ok {
		if typ, _ := r.driverType(src.Driver); !isITDriver(typ) {
			r.add(in.Pos, "instance %s: wire: %s: write: on a to: member names an IT-hardware manifest write (snmp, redfish); a %s command takes its address keys directly", in.Name, path, typ)
		}
	}
}
