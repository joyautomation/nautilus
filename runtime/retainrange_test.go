package runtime

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/retain"
)

// A saved value outside its tag's range is kept, and said once at the load.
func TestRestoredValueOutOfRangeIsLogged(t *testing.T) {
	var buf bytes.Buffer
	min, max := 0.0, 40.0
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	r, err := New(Options{
		Program: "PROGRAM main\nVAR_EXTERNAL Sp, Ok : REAL; END_VAR\nSp := Sp; Ok := Ok;\nEND_PROGRAM\n",
		Tags: []TagDef{
			Setpoint("Sp", 10.0, Range(&min, &max)),
			Setpoint("Ok", 10.0, Range(&min, &max)),
		},
		Retain: &fakeStore{state: retain.State{Tags: map[string]any{"Sp": 90.0, "Ok": 20.0}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.loadRetained(); err != nil {
		t.Fatal(err)
	}
	if v, _ := r.Tags().ReadPath("Sp"); v != 90.0 {
		t.Errorf("Sp = %v, want the saved 90 kept", v)
	}
	log := buf.String()
	if got := strings.Count(log, "outside its tag's range"); got != 1 {
		t.Fatalf("%d lines, want 1:\n%s", got, log)
	}
	for _, want := range []string{"tag=Sp", "value=90", "min=0", "max=40"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q in %s", want, log)
		}
	}
}
