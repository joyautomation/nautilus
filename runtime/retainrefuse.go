package runtime

import "github.com/joyautomation/nautilus/lang/ir"

// refusedValue is a saved value a load did not restore because it does not
// fit the declared type of what it was saved for (#2148): a type changed
// between two versions of a project, or a file edited by hand. What it was
// for keeps the value it has, which at a start is its initial value, and
// the next save writes that over the saved one.
//
// This is not a store that could not be read (retainLoadFailed): every
// value that fits is restored. It is reported once per value, with the
// saved value, since the store will not hold it for long.
type refusedValue struct {
	name  string   // the tag, or the variable's path in its program or instance
	typ   *ir.Type // declared; nil when only the seed says what it is
	saved any      // as decoded from the store
	keeps ir.Value
	err   error
	// null: a null member left out of a struct whose other members were
	// restored (dropNulls). Logged only: no retain error, no fault.
	null bool
}

func (e *refusedValue) Error() string { return e.err.Error() }
func (e *refusedValue) Unwrap() error { return e.err }
