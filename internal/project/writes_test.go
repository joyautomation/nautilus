package project

import (
	"strings"
	"testing"
)

// target.logix.writes: only "allowed" allows; absent and "refused" do
// not, and any other value is an error, never allowed.
func TestLogixTargetWritesAllowed(t *testing.T) {
	for _, c := range []struct {
		v       string
		allowed bool
		err     bool
	}{{"", false, false}, {"refused", false, false}, {"allowed", true, false}, {"yes", false, true}, {"Allowed", false, true}} {
		ok, err := (&LogixTarget{Writes: c.v}).WritesAllowed()
		if ok != c.allowed || (err != nil) != c.err {
			t.Errorf("%q: allowed %v, err %v", c.v, ok, err)
		}
		if err != nil && !strings.Contains(err.Error(), `target.logix.writes: "`+c.v+`" is neither allowed nor refused (the default)`) {
			t.Errorf("%q: %v", c.v, err)
		}
	}
}
