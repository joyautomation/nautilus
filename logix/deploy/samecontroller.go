package deploy

import (
	"context"

	"github.com/joyautomation/nautilus/logix/logixd"
)

// An online edit goes to the controller it was planned on. A minute (the
// command line), ten (a plan in the editor) or hours (a session) pass
// between the two, and the comm path can reach another controller by then.
// So who answers there is read for the plan and again right before each
// send, whether or not target.logix.serial pins one.

// sameController refuses an edit when the controller at commPath is not the
// one read for its plan (nil: it could not be read then, and was said so).
// One that no longer says who it is, is refused too.
func sameController(ctx context.Context, c *logixd.Client, commPath string, planned *logixd.Identity) error {
	if planned == nil {
		return nil
	}
	now, note := readIdentity(ctx, c, commPath)
	switch {
	case now == nil:
		return &MismatchError{What: "planned", Project: formatSerial(planned.Serial), Note: note}
	case now.Serial != planned.Serial || now.Vendor != planned.Vendor:
		return &MismatchError{What: "planned", Controller: formatSerial(now.Serial), Project: formatSerial(planned.Serial)}
	}
	return nil
}

// unknownController is the line an edit says when who it was planned on
// could not be read.
const unknownController = "NOT CHECKED: whether the comm path still reaches the controller that was uploaded (its serial could not be read): %s"
