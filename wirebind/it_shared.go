package wirebind

import (
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
)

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
	// Set is an SNMP write's set: map (command value -> wire integer).
	Set map[string]int64
	// Target is the kind of the hw member the write acts on (BOOL, INT):
	// a setting's member must have it, as the driver coerces to it.
	// TypeVoid when unknown.
	Target ir.TypeKind
}

// setKeys is a write's set: keys, sorted, for a message.
func (w ITWrite) setKeys() string {
	keys := make([]string, 0, len(w.Set))
	for k := range w.Set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}
