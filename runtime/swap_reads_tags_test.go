//go:build !js

package runtime

import (
	"errors"
	"strings"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
)

// An online edit that reads a global no tag declares, before any program
// writes it, is refused before it goes in: installed, it would fault every
// scan with "undefined tag". An edit that names a new global it
// writes first, or reads a declared tag that holds no value yet, goes in.
func TestSwapRefusesAReadOfNoTag(t *testing.T) {
	const boot = "PROGRAM Test\nVAR_EXTERNAL SP : REAL; END_VAR\nVAR Out : REAL; END_VAR\nOut := SP * 2.0;\nEND_PROGRAM\n"
	newRT := func(t *testing.T) *Runtime {
		t.Helper()
		rt, err := New(Options{
			Program: boot,
			Driver:  nio.NewMemory(),
			Tags:    []TagDef{Setpoint("SP", 5.0), Input("Level")}, // Level: declared, nothing delivered
			Tasks:   []Task{{Name: "aux", Scan: time.Hour, Program: "PROGRAM Aux\nVAR_EXTERNAL Made : REAL; END_VAR\nMade := 4.0;\nEND_PROGRAM\n"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}
	edit := func(decl, body string) string {
		return "PROGRAM Test\nVAR_EXTERNAL SP : REAL; " + decl + " END_VAR\nVAR Out : REAL; END_VAR\n" + body + "\nEND_PROGRAM\n"
	}
	for _, c := range []struct {
		name, src string
		refused   bool
	}{
		{"reads a tag nothing declares", edit("Gain : REAL;", "Out := SP * Gain;"), true},
		{"reads it on one branch only", edit("Gain : REAL;", "IF SP > 1.0 THEN Out := Gain; END_IF;"), true},
		{"a seal-in on it", edit("Gain : BOOL;", "Gain := (SP > 1.0) OR Gain;"), true},
		{"writes it first", edit("Gain : REAL;", "Gain := 3.0;\nOut := SP * Gain;"), false},
		{"a value the store holds", edit("Held : REAL;", "Out := Held;"), false},
		{"another program writes it", edit("Made : REAL;", "Out := SP * Made;"), false},
		{"a declared tag with no value yet", edit("Level : REAL;", "Out := Level;"), false},
		{"unwritten only if a loop runs zero times", strings.Replace(edit("Gain : REAL;", "FOR i := 1 TO TRUNC(SP) DO Gain := 1.0; END_FOR;\nOut := Gain;"), "Out : REAL;", "Out : REAL; i : DINT;", 1), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			rt := newRT(t)
			rt.Tags().Set("Held", 2.0) // set from outside: no declaration
			for _, swap := range []struct {
				how string
				do  func() error
			}{
				{"PreviewWarm", func() error { _, err := rt.Program().PreviewWarm(c.src); return err }},
				{"PreviewWarmGroup", func() error {
					_, err := rt.PreviewWarmGroup(map[string]string{MainTaskName: c.src})
					return err
				}},
				{"SwapWarm", func() error { _, err := rt.Program().SwapWarm(c.src); return err }},
			} {
				err := swap.do()
				if !c.refused {
					if err != nil {
						t.Fatalf("%s: %v, want it to go in", swap.how, err)
					}
					continue
				}
				if err == nil {
					t.Fatalf("%s went in, want a refusal: it faults every scan", swap.how)
				}
				if !strings.Contains(err.Error(), "Gain is not a tag of this controller") {
					t.Errorf("%s: %v, want it to name Gain as no tag", swap.how, err)
				}
				var te *TaskError
				if swap.how == "PreviewWarmGroup" && (!errors.As(err, &te) || te.Task != MainTaskName || te.Compile) {
					t.Errorf("%s: %#v, want a *TaskError for task main, not a compile error", swap.how, err)
				}
			}
			if c.refused {
				if rt.Program().Source() != boot {
					t.Errorf("a refused edit changed the program")
				}
				if err := rt.Program().Run(rt.Tags()); err != nil {
					t.Errorf("the running program faults after a refused edit: %v", err)
				}
			}
		})
	}
}

// In a group, what the other programs write is what they will write: an
// edit that stops aux writing Made, while main reads it, is refused, and
// one where aux starts writing a new name main reads goes in.
func TestGroupSwapCountsTheEditedWriters(t *testing.T) {
	rt, err := New(Options{
		Program: "PROGRAM Test\nVAR_EXTERNAL Made : REAL; END_VAR\nVAR Out : REAL; END_VAR\nOut := Made;\nEND_PROGRAM\n",
		Driver:  nio.NewMemory(),
		Tasks:   []Task{{Name: "aux", Scan: time.Hour, Program: "PROGRAM Aux\nVAR_EXTERNAL Made : REAL; END_VAR\nMade := 4.0;\nEND_PROGRAM\n"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	const quietAux = "PROGRAM Aux\nVAR x : REAL; END_VAR\nx := 1.0;\nEND_PROGRAM\n"
	_, err = rt.PreviewWarmGroup(map[string]string{"aux": quietAux, MainTaskName: rt.Program().Source() + " "})
	if err == nil || !strings.Contains(err.Error(), "Made is not a tag of this controller") {
		t.Errorf("aux stops writing Made that main reads: %v, want a refusal naming Made", err)
	}
	_, err = rt.PreviewWarmGroup(map[string]string{
		"aux":        "PROGRAM Aux\nVAR_EXTERNAL Made : REAL; Fresh : REAL; END_VAR\nMade := 4.0;\nFresh := 1.0;\nEND_PROGRAM\n",
		MainTaskName: "PROGRAM Test\nVAR_EXTERNAL Fresh : REAL; END_VAR\nVAR Out : REAL; END_VAR\nOut := Fresh;\nEND_PROGRAM\n",
	})
	if err != nil {
		t.Errorf("aux starts writing Fresh that main reads: %v, want it to go in", err)
	}
}

// What runs goes in again: each program's own source, re-installed before
// any driver delivered and with a driver input no tag declares, is not
// refused. And a replay (a restart, a takeover) puts back an edit that was
// taken without the check: what it reads may be in no store yet.
func TestSwapReadsCheckLetsWhatRunsIn(t *testing.T) {
	rt, err := New(Options{
		Program: "PROGRAM Test\nVAR_EXTERNAL Raw : REAL; Level : REAL; END_VAR\nVAR Out : REAL; END_VAR\nOut := Raw + Level;\nEND_PROGRAM\n",
		Driver:  nio.NewMemory(),
		Inputs:  []string{"Raw"}, // the driver's point, no TagDef
		Tags:    []TagDef{Input("Level")},
		Tasks:   []Task{{Name: "aux", Scan: time.Hour, Program: "PROGRAM Aux\nVAR_EXTERNAL Level : REAL; END_VAR\nVAR x : REAL; END_VAR\nx := Level;\nEND_PROGRAM\n"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{MainTaskName, "aux"} {
		if _, err := rt.TaskProgram(task).PreviewWarm(rt.TaskProgram(task).Source()); err != nil {
			t.Errorf("task %s's own source: %v, want it to go in", task, err)
		}
	}
	reads := "PROGRAM Test\nVAR_EXTERNAL Gain : REAL; END_VAR\nVAR Out : REAL; END_VAR\nOut := Gain;\nEND_PROGRAM\n"
	if _, err := rt.PreviewWarmGroup(map[string]string{MainTaskName: reads}); err == nil {
		t.Fatal("an edit reading Gain went in; the replay below proves nothing")
	}
	if err := rt.replayEdits(map[string]string{MainTaskName: reads}); err != nil {
		t.Errorf("a replay of a taken edit: %v, want it put back", err)
	}
}

// A declared tag that holds no value and that no program writes is no more
// there than an undeclared one: an output with no type and no init, read
// by a seal-in, faults every scan with "undefined tag". Refused.
func TestSwapRefusesAReadOfADeclaredTagThatHoldsNothing(t *testing.T) {
	rt, err := New(Options{
		Program: "PROGRAM Test\nVAR b : BOOL; END_VAR\nb := TRUE;\nEND_PROGRAM\n",
		Driver:  nio.NewMemory(),
		Tags:    []TagDef{Output("Q")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, held := rt.Tags().Canonical("Q"); held {
		t.Fatal("the store holds Q: the case below proves nothing")
	}
	src := "PROGRAM Test\nVAR_EXTERNAL Q : BOOL; END_VAR\nVAR b : BOOL; END_VAR\nb := TRUE;\nQ := b OR Q;\nEND_PROGRAM\n"
	if _, err := rt.Program().SwapWarm(src); err == nil || !strings.Contains(err.Error(), "Q ") {
		t.Errorf("a seal-in on Q, declared and holding nothing: %v, want a refusal naming Q", err)
	}
	if err := rt.Program().Run(rt.Tags()); err != nil {
		t.Errorf("the running program faults after a refused edit: %v", err)
	}
}
