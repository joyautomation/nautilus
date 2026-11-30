package wirebind

// ITTag is what an IT-hardware manifest says about one of its struct tags
// (Env.ITTag, read by the project on a controller; nil in the browser).
type ITTag struct {
	// Type is the hw type the tag is a value of ("SwitchPort").
	Type string
	// Source is the manifest source that polls it.
	Source string
}

func isITDriver(t string) bool { return t == "snmp" || t == "redfish" || t == "prometheus" }
