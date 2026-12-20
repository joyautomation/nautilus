package logixd

// What a download was planned on, for the agent to compare right before the
// controller is changed (tools/logixd/PlanCheck.cs).

// Expect describes the project a request was planned to send and the
// controller it was planned on. A field left empty is not compared, and the
// agent says so.
type Expect struct {
	// SHA256 is the file's hash and Changes the number of calls that changed
	// the project since this session opened it.
	SHA256  string `json:"sha256,omitempty"`
	Changes *int   `json:"changes,omitempty"`
	// CommPath is where the session must point.
	CommPath string `json:"commPath,omitempty"`
	// Serial, Vendor and Product are the controller's Identity, Controller
	// the name of the project it holds, and State whether it runs now
	// (StateRun, StateStopped): now, not when it was planned, since a deploy
	// stops it in a call of its own.
	Serial     *uint32 `json:"serial,omitempty"`
	Vendor     *uint16 `json:"vendor,omitempty"`
	Product    string  `json:"product,omitempty"`
	Controller string  `json:"controller,omitempty"`
	State      string  `json:"state,omitempty"`
}

// The states Expect.State knows. Test mode is stopped.
const (
	StateRun     = "run"
	StateStopped = "stopped"
)

// The facts naut tells apart by name, as the agent names them in PlanChecked
// and in Error.Differs. The others are about the controller.
const (
	FactFile     = "file"
	FactChanges  = "changes to the open project"
	FactRunState = "run state"
)

// PlanChecked is what the agent compared, and what it could not.
type PlanChecked struct {
	Checked    []string     `json:"checked"`
	NotChecked []NotChecked `json:"notChecked"`
}

// NotChecked is one thing the agent did not compare, and why.
type NotChecked struct {
	What string `json:"what"`
	Why  string `json:"why"`
}

// IsPlanMismatch is whether the agent refused a request because the open
// project or the controller is not what Expect said. Nothing was changed by
// that request.
func IsPlanMismatch(err error) bool { return Kind(err) == "plan_mismatch" }
