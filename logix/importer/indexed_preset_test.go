package importer

import (
	"slices"
	"strings"
	"testing"
)

// A block call on an element of an array the routine runs at a computed
// index (ts[i], or ts[2] beside a ts[i]) runs, in Logix, on whatever the
// element's .PRE holds: another call on the array may have set it. A
// nautilus call binds its preset, and the writer sets it with a MOVE onto
// .PRE right ahead of the call, which would overwrite that preset. So a
// call with no MOVE right ahead of it to fold is refused, the reason naming
// its rung and the MOVE the write would add; a call with one is carried and
// goes back as it was. In a program and in an Add-On Instruction alike,
// whose writer used to panic on a block it runs at a computed index.
func TestACallOnAnIndexedElementWithNoPresetAheadIsRefused(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "c:BOOL", "i:DINT", "j:DINT", "ts:TIMER[4]", "us:TIMER[4]=800", "ks:COUNTER[4]", "t:TIMER=1000"}
	for _, c := range []struct {
		name  string
		rungs []string
		// refused: the rung the new reason refuses, and the reason; ""
		// for a routine that is complete and goes back as it was.
		refused, why string
		// aoi: also in an Add-On Instruction (the rung's tags are
		// pulseTags').
		aoi bool
	}{
		{"a TON at a computed index", []string{"XIC(a)TON(ts[i],?,?);"},
			"XIC(a)TON(ts[i],?,?);", "TON(ts[i]) on rung 0 runs on the preset its element holds, with no MOVE onto ts[i].PRE right ahead of it; nautilus binds a preset at each call, so the write would add MOVE(0,ts[i].PRE) ahead of it", true},
		{"a TOF at a computed index", []string{"XIC(a)TOF(ts[i],?,?);"},
			"XIC(a)TOF(ts[i],?,?);", "TOF(ts[i]) on rung 0 runs on the preset its element holds, with no MOVE onto ts[i].PRE right ahead of it", true},
		{"a CTU at a computed index", []string{"XIC(a)CTU(ks[i],?,?);"},
			"XIC(a)CTU(ks[i],?,?);", "CTU(ks[i]) on rung 0 runs on the preset its element holds, with no MOVE onto ks[i].PRE right ahead of it; nautilus binds a preset at each call, so the write would add MOVE(0,ks[i].PRE) ahead of it", false},
		{"the array's presets in the export", []string{"XIC(a)TON(us[i],?,?);"},
			"XIC(a)TON(us[i],?,?);", "so the write would add MOVE(800,us[i].PRE) ahead of it", false},
		{"a second call after one with its MOVE", []string{"MOVE(500,ts[i].PRE);", "XIC(a)TON(ts[i],?,?);", "XIC(b)TON(ts[i],?,?);"},
			"XIC(b)TON(ts[i],?,?);", "TON(ts[i]) on rung 2 runs on the preset its element holds", true},
		{"a MOVE onto another element ahead", []string{"MOVE(500,ts[j].PRE);", "XIC(a)TON(ts[i],?,?);"},
			"XIC(a)TON(ts[i],?,?);", "TON(ts[i]) on rung 1 runs on the preset its element holds", false},
		{"a literal element of an array run at a computed index", []string{"MOVE(500,ts[i].PRE);", "XIC(a)TON(ts[i],?,?);", "XIC(b)TON(ts[2],?,?);"},
			"XIC(b)TON(ts[2],?,?);", "TON(ts[2]) on rung 2 runs on the preset its element holds, with no MOVE onto ts[2].PRE right ahead of it; nautilus binds a preset at each call, so the write would add MOVE(0,ts[2].PRE) ahead of it", true},
		{"a literal element first", []string{"XIC(b)TON(ts[2],?,?);", "MOVE(500,ts[i].PRE);", "XIC(a)TON(ts[i],?,?);"},
			"XIC(b)TON(ts[2],?,?);", "TON(ts[2]) on rung 0 runs on the preset its element holds", true},
		{"a RES right ahead of the TON, no MOVE", []string{"XIC(b)RES(ts[i]);", "XIC(a)TON(ts[i],?,?);"},
			"XIC(a)TON(ts[i],?,?);", "TON(ts[i]) on rung 1 runs on the preset its element holds", true},
		{"a continuation's TON", []string{"XIC(a)CTU(ks[1],?,?);", "XIC(ks[1].DN)TON(ts[i],?,?);"},
			"XIC(ks[1].DN)TON(ts[i],?,?);", "TON(ts[i]) on rung 1 runs on the preset its element holds", false},

		{"a MOVE right ahead of each call", []string{"MOVE(500,ts[i].PRE);", "XIC(a)TON(ts[i],?,?);", "MOVE(300,ts[2].PRE);", "XIC(b)TON(ts[2],?,?);"}, "", "", true},
		{"a MOVE right ahead of a counter's call", []string{"MOVE(5,ks[i].PRE);", "XIC(a)CTU(ks[i],?,?);"}, "", "", false},
		// An array of TONR in an Add-On Instruction does not compile yet.
		{"a MOVE and a RES right ahead of the TON", []string{"MOVE(500,ts[i].PRE);", "XIC(b)RES(ts[i]);", "XIC(a)TON(ts[i],?,?);"}, "", "", false},
		{"literal elements only", []string{"XIC(a)TON(ts[1],?,?);", "XIC(b)TON(ts[2],?,?);"}, "", "", true},
		{"a plain timer", []string{"XIC(a)TON(t,?,?);"}, "", "", true},
		{"a computed element read, a literal one run", []string{"XIC(ts[i].DN)OTE(c);", "XIC(a)TON(ts[2],?,?);"}, "", "", true},
	} {
		places := []pulsePlace{{"program", func(rungs ...string) []byte { return miniL5X(tags, rungs...) }, "Main.ld"}}
		if c.aoi {
			places = append(places, pulsePlaces[1])
		}
		for _, pl := range places {
			t.Run(c.name+"/"+pl.name, func(t *testing.T) {
				p := mustImport(t, pl.doc(c.rungs...))
				src := string(p.Files[pl.file])
				if c.refused == "" {
					if p.Complete != p.Routines {
						t.Fatalf("want complete\n%s", src)
					}
					if _, back, _ := pl.back(t, p); !slices.Equal(back, c.rungs) {
						t.Errorf("written back\n  %s\nwant\n  %s\n%s", strings.Join(back, "\n  "), strings.Join(c.rungs, "\n  "), src)
					}
					return
				}
				if p.Complete == p.Routines {
					t.Fatalf("want not complete\n%s", src)
				}
				found := false
				for _, n := range p.Notes {
					found = found || n.Text == c.refused && n.Reason == "preset" && strings.Contains(n.Why, c.why)
				}
				if !found || !strings.Contains(src, "// not imported (preset: ") || !strings.Contains(src, "): "+c.refused+"\n") {
					t.Errorf("want %s refused: %s\n%s", c.refused, c.why, src)
				}
			})
		}
	}
}
