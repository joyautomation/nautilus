package deploy

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// The read-back of a refused import proves the controller unchanged only
// when it is the routine held before and the text sent was another.
func TestRoutineHeld(t *testing.T) {
	st := func(text string) *l5x.RoutineLogic { return &l5x.RoutineLogic{Type: "ST", Text: text} }
	old, sent := st("a := 1;\n"), st("a := 2;\n")
	for _, c := range []struct {
		name              string
		before, now, sent *l5x.RoutineLogic
		want              bool
	}{
		{"the controller holds what it held, and another text was sent", old, st("a := 1;\n"), sent, true},
		{"the controller holds the sent text", old, st("a := 2;\n"), sent, false},
		{"the controller holds something else", old, st("a := 3;\n"), sent, false},
		{"the text sent is the old text: the compare proves nothing", old, st("a := 1;\n"), st("a := 1;\n"), false},
		{"no read back", old, nil, sent, false},
		{"no earlier read", nil, old, sent, false},
	} {
		if got := routineHeld(c.before, c.now, c.sent); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
