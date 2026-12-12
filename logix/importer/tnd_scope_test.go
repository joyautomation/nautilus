package importer

import (
	"os"
	"strings"
	"testing"
)

// TND ends the routine it is in, nothing more or less. Checked on an Echo
// controller (10 ms periodic tasks, three programs; counters after each
// TND point): in a JSR'd routine the caller's next rung ran every scan and
// the routine's own later rung never; in a main routine the next program in
// the task ran every scan and the routine's later rung never; in an
// Add-On Instruction the rung after the call ran every scan and the
// instruction's later rung never (#1844). Each of those is its own program
// or block in nautilus, where ( RETURN ) ends exactly that, so all three
// import. testdata/tnd_scope.L5X is the project that ran.
func TestTNDEndsOnlyItsRoutine(t *testing.T) {
	doc, err := os.ReadFile("testdata/tnd_scope.L5X")
	if err != nil {
		t.Fatal(err)
	}
	p := mustImport(t, doc)
	for _, f := range p.Files {
		if strings.Contains(string(f), "TND") {
			t.Errorf("a TND stayed unimported:\n%s", f)
		}
	}
	var returns int
	for name, f := range p.Files {
		n := strings.Count(string(f), "( RETURN )")
		returns += n
		t.Logf("%s: %d RETURN", name, n)
	}
	if returns != 3 {
		t.Errorf("want the 3 TNDs (JSR'd routine, main routine, AOI) imported as ( RETURN ), got %d", returns)
	}
}
