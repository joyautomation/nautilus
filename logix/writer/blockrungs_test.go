package writer

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// Every block written in one pass is what each written alone is, and a
// block the writer refuses has its own refusal: the other is still written.
func TestBlockRungsIsEachAlone(t *testing.T) {
	b, err := os.ReadFile("testdata/conformance/aoi/lib/motor.ld")
	if err != nil {
		t.Fatal(err)
	}
	motor := string(b)
	bad := `(* @logix created-date: "Sat Aug 22 00:00:00 2026" *)` + "\n" + strings.ReplaceAll(motor, "MotorStarter", "MotorStarter2")
	libs := []string{motor, bad}
	for _, order := range [][]string{{"MotorStarter", "MotorStarter2"}, {"MotorStarter2", "MotorStarter"}} {
		checkBlockRungs(t, order, libs)
	}
}

func checkBlockRungs(t *testing.T, order, libs []string) {
	t.Helper()
	got := BlockRungs(order, libs...)
	for _, name := range []string{"MotorStarter", "MotorStarter2"} {
		rungs, diags, err := WrittenRungs("", name, "", nil, libs...)
		want := BlockWrite{Rungs: rungs, Diags: diags, Err: err}
		if !reflect.DeepEqual(got[name], want) {
			t.Errorf("%s: one pass %+v, alone %+v", name, got[name], want)
		}
	}
	if len(got["MotorStarter"].Rungs) == 0 || len(got["MotorStarter"].Diags) > 0 {
		t.Errorf("MotorStarter not written: %+v", got["MotorStarter"])
	}
	if d := got["MotorStarter2"].Diags; len(d) == 0 || !strings.Contains(d[0].Message, "created-date") {
		t.Errorf("MotorStarter2 not refused for its date: %+v", got["MotorStarter2"])
	}
}
