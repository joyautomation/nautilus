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

// ITWrite is what an IT-hardware manifest says about one of its writes:
// (Env.ITWrites), for a to: member that names it (#1458 slice 15b).
type ITWrite struct {
	// Name is the write's name as the manifest spells it, Tag the struct
	// tag it acts on.
	Name, Tag string
	// Action: kind: action, or no kind: (false: kind: setting).
	Action bool
	// Value is the fixed value a Redfish write gives its members (value:),
	// 0 for none; Redfish says the write is a ComputerSystem.Reset.
	Value   int64
	Redfish bool
	// Set is an SNMP write's set: keys ("true", "false", "3").
	Set []string
}
