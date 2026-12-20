package importer

import (
	"slices"
	"strings"
	"testing"
)

// The writer moves a copy of a block's output to a rung after the block's
// rung, and a preset or a reset to a rung ahead of it (l5x.NamesTag). The
// import folds those rungs into the call only where the rung between them
// does not name what they copy or read: a copy whose target a continuation
// of the counter names stays a rung of its own after it, a preset MOVE or
// a timer's reset whose source the block's rung writes ahead of the block
// stays a rung of its own ahead of it. Each comes back as the export has
// it, complete, and nautilus runs it in the controller's order.
func TestCopyAndPresetFoldsKeepTheScanOrder(t *testing.T) {
	for _, c := range []struct {
		name     string
		rungs    []string
		ladder   string // a line of the import
		not      string // in no line of it
		complete bool
	}{
		{"a continuation reads the copy's target", []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(k.DN)XIC(x)OTE(y);", "XIC(k.DN)OTE(x);"},
			"k.Q ( x )", "Q => x", true},
		{"a continuation writes the copy's target", []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(k.DN)XIC(z)OTE(x);", "XIC(k.DN)OTE(x);"},
			"k.Q ( x )", "Q => x", true},
		// the copy folds only right behind the reset, as before: a
		// continuation between keeps it a rung, whatever it names
		{"a continuation names another tag", []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(k.DN)XIC(z)OTE(y);", "XIC(k.DN)OTE(x);"},
			"k.Q ( x )", "Q => x", true},
		{"the reset reads the copy's target: the call's own input", []string{"XIC(a)CTU(k,?,?);", "XIC(b)XIC(x)RES(k);", "XIC(k.DN)OTE(x);"},
			"a k:CTU(PV := 5, R := AND(b, x), Q => x)", "", true},
		{"the block's rung writes the preset's source ahead of the block", []string{"MOVE(n,k.PRE);", "XIC(a)MOVE(5,n)CTU(k,?,?);"},
			"{ k_PRE := n }", "PV := n", true},
		{"the block's rung reads the preset's source ahead of the block: the counter's own PRE keeps the MOVE a rung", []string{"MOVE(n,k.PRE);", "XIC(a)GT(n,1)CTU(k,?,?);"},
			"a GT(n, 1) k:CTU(PV := k_PRE)", "", true},
		{"the block's rung writes the source after the block: the counter's own PRE keeps the MOVE a rung", []string{"MOVE(n,k.PRE);", "XIC(a)CTU(k,?,?);", "XIC(k.DN)MOVE(5,n);"},
			"a k:CTU(PV := k_PRE) { n := 5 }", "", true},
		// a timer's reset is not carried apart from its TON (TIMER instance):
		// the routine is not complete, as it was not before (the writer
		// refused the coil mid-rung on a tag its helper rung names)
		{"the block's rung writes a timer reset's operand ahead of the timer", []string{"XIC(b)RES(t);", "XIC(a)OTE(b)TON(t,?,?);"},
			"a ( b ) t:TON(PT := T#1S)", "Reset := b", false},
		{"the block's rung writes an element the source indexes: the counter's own PRE keeps the MOVE a rung", []string{"MOVE(n,k.PRE);", "XIC(a)MOVE(5,arr[n])CTU(k,?,?);"},
			"a { arr[n] := 5 } k:CTU(PV := k_PRE)", "", true},
	} {
		for _, pl := range pulsePlaces[:1] {
			t.Run(c.name+"/"+pl.name, func(t *testing.T) {
				p := mustImport(t, pl.doc(c.rungs...))
				src := string(p.Files[pl.file])
				if !strings.Contains(src, "    "+c.ladder+"\n") || c.not != "" && strings.Contains(src, c.not) {
					t.Errorf("want the line %s (and no %q):\n%s", c.ladder, c.not, src)
				}
				if c.complete == strings.Contains(src, "NOT deployable") {
					t.Fatalf("want complete %v:\n%s", c.complete, src)
				}
				if !c.complete {
					if !strings.Contains(src, "write b ahead of its TON") {
						t.Errorf("want the reset's reason:\n%s", src)
					}
					return
				}
				if _, back, _ := pl.back(t, p); !slices.Equal(back, c.rungs) {
					t.Errorf("written back\n  %s\nwant\n  %s\n%s", strings.Join(back, "\n  "), strings.Join(c.rungs, "\n  "), src)
				}
			})
		}
	}
}

// An edge's one-shot the writer sets ahead of the rung reads its contact
// there: where the rung writes the contact's tag ahead of the contact on
// the one-shot's bit, the helper is no edge of the writer's, and stays a
// one-shot of the program's own that nautilus runs where it stood. A write
// after the contact folds as before.
func TestEdgeWrittenAheadStaysARung(t *testing.T) {
	tags := []string{"a:BOOL", "y:BOOL", "flags:DINT", "rt_r1_flags_3:BOOL", "rt_r1_flags_3_Q:BOOL"}
	for _, c := range []struct {
		name   string
		rungs  []string
		ladder string
	}{
		{"a box writes the word ahead", []string{"XIC(flags.3)OSR(rt_r1_flags_3,rt_r1_flags_3_Q);", "XIC(a)MOVE(0,flags)XIC(rt_r1_flags_3_Q)OTE(y);"},
			"flags.3 ( P rt_r1_flags_3_Q ) ( rt_r1_flags_3 )"},
		{"a box writes the word after", []string{"XIC(flags.3)OSR(rt_r1_flags_3,rt_r1_flags_3_Q);", "XIC(a)XIC(rt_r1_flags_3_Q)MOVE(0,flags)OTE(y);"},
			"a +flags.3 { flags := 0 } ( y )"},
	} {
		p := mustImport(t, miniL5X(tags, c.rungs...))
		src := string(p.Files["Main.ld"])
		if !strings.Contains(src, "    "+c.ladder+"\n") || strings.Contains(src, "NOT deployable") {
			t.Errorf("%s: want the line %s, complete:\n%s", c.name, c.ladder, src)
		}
	}
}
